package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"strings"

	"tgw/internal/crypto"
	"tgw/internal/model"
)

// 本文件负责知识库嵌入模型与重排模型的全局配置存取（FR-238、FR-246；data-model.md 2.5.1 节）。
// 配置存放在 settings 表的 rag.embedding.* / rag.rerank.* 键中；API Key 使用主密钥 AES-256-GCM 加密，
// 附加认证数据分别为 rag:embedding 与 rag:rerank。

func ragModelKeyPrefix(kind model.RAGModelKind) string {
	return "rag." + string(kind) + "."
}

func ragModelAAD(kind model.RAGModelKind) []byte {
	return []byte("rag:" + string(kind))
}

func ragModelKeys(kind model.RAGModelKind) []string {
	p := ragModelKeyPrefix(kind)
	return []string{p + "baseUrl", p + "model", p + "apiKeyCt", p + "apiKeyNonce", p + "apiKeyHint"}
}

// GetRAGModelConfig 读取并解密指定类型的知识库模型配置，同时返回脱敏视图。
// 内部需要调用外部服务时使用；读接口应只序列化返回的 view，绝不把 cfg.APIKey 暴露出去。
func (s *Store) GetRAGModelConfig(ctx context.Context, kind model.RAGModelKind) (model.RAGModelConfig, model.RAGModelConfigView, error) {
	if !kind.Valid() {
		return model.RAGModelConfig{}, model.RAGModelConfigView{}, model.Invalid("不支持的模型类型「%s」", kind)
	}
	vals, err := s.readSettingsKeys(ctx, ragModelKeys(kind))
	if err != nil {
		return model.RAGModelConfig{}, model.RAGModelConfigView{}, err
	}
	p := ragModelKeyPrefix(kind)
	cfg := model.RAGModelConfig{
		BaseURL: strings.TrimSpace(vals[p+"baseUrl"]),
		Model:   strings.TrimSpace(vals[p+"model"]),
	}
	ctB64 := vals[p+"apiKeyCt"]
	nonceB64 := vals[p+"apiKeyNonce"]
	hint := vals[p+"apiKeyHint"]

	keySet := ctB64 != "" && nonceB64 != ""
	if keySet {
		ct, err := base64.StdEncoding.DecodeString(ctB64)
		if err != nil {
			return model.RAGModelConfig{}, model.RAGModelConfigView{}, fmt.Errorf("解码知识库 %s 凭据密文失败：%w", kind, err)
		}
		nonce, err := base64.StdEncoding.DecodeString(nonceB64)
		if err != nil {
			return model.RAGModelConfig{}, model.RAGModelConfigView{}, fmt.Errorf("解码知识库 %s 凭据随机数失败：%w", kind, err)
		}
		plain, err := crypto.Open(s.key, ragModelAAD(kind), ct, nonce)
		if err != nil {
			return model.RAGModelConfig{}, model.RAGModelConfigView{}, fmt.Errorf("解密知识库 %s 凭据失败：%w", kind, err)
		}
		cfg.APIKey = string(plain)
	}
	view := model.RAGModelConfigView{
		BaseURL:    cfg.BaseURL,
		Model:      cfg.Model,
		KeySet:     keySet,
		KeyHint:    hint,
		Configured: cfg.Configured(),
	}
	return cfg, view, nil
}

// GetRAGModelConfigView 仅读取脱敏视图，不解密密文（供看板 GET 接口使用）。
func (s *Store) GetRAGModelConfigView(ctx context.Context, kind model.RAGModelKind) (model.RAGModelConfigView, error) {
	if !kind.Valid() {
		return model.RAGModelConfigView{}, model.Invalid("不支持的模型类型「%s」", kind)
	}
	vals, err := s.readSettingsKeys(ctx, ragModelKeys(kind))
	if err != nil {
		return model.RAGModelConfigView{}, err
	}
	p := ragModelKeyPrefix(kind)
	baseURL := strings.TrimSpace(vals[p+"baseUrl"])
	modelName := strings.TrimSpace(vals[p+"model"])
	keySet := vals[p+"apiKeyCt"] != "" && vals[p+"apiKeyNonce"] != ""
	return model.RAGModelConfigView{
		BaseURL:    baseURL,
		Model:      modelName,
		KeySet:     keySet,
		KeyHint:    vals[p+"apiKeyHint"],
		Configured: baseURL != "" && modelName != "",
	}, nil
}

// SaveRAGModelConfig 保存或清除知识库模型配置。
//   - in.Clear 为真：清除配置；若 kind 为 embedding 且原索引存在向量或模型，则在同一事务内作废旧向量。
//   - in.APIKey 为空字符串：保留原有加密凭据与掩码（不覆盖）。
//   - 更换嵌入模型名（与 rag_index_state.model 不同）时，同一事务内作废旧向量（清空 rag_vectors、
//     文档 index_status 重置为 pending、保留 rag_chunks），并返回 vectorsInvalidated = true。
func (s *Store) SaveRAGModelConfig(ctx context.Context, kind model.RAGModelKind, in model.RAGModelConfigInput) (model.RAGModelConfigView, bool, error) {
	if !kind.Valid() {
		return model.RAGModelConfigView{}, false, model.Invalid("不支持的模型类型「%s」", kind)
	}
	p := ragModelKeyPrefix(kind)
	var view model.RAGModelConfigView
	var invalidated bool

	err := s.InTx(ctx, func(tx *sql.Tx) error {
		if in.Clear {
			for _, k := range ragModelKeys(kind) {
				if _, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key = ?", k); err != nil {
					return err
				}
			}
			if kind == model.RAGModelEmbedding {
				inv, err := invalidateRAGVectorsTx(ctx, tx, "")
				if err != nil {
					return err
				}
				invalidated = inv
			}
			view = model.RAGModelConfigView{}
			return nil
		}

		normBase, normModel, err := model.ValidateRAGModelConfig(kind, in.BaseURL, in.Model)
		if err != nil {
			return err
		}

		// 读取旧键，以便空 apiKey 时保留原密文与掩码。
		oldVals, err := readSettingsKeysTx(ctx, tx, ragModelKeys(kind))
		if err != nil {
			return err
		}

		toWrite := map[string]string{
			p + "baseUrl": normBase,
			p + "model":   normModel,
		}
		keySet := oldVals[p+"apiKeyCt"] != "" && oldVals[p+"apiKeyNonce"] != ""
		hint := oldVals[p+"apiKeyHint"]

		if in.APIKey != "" {
			ct, nonce, err := crypto.Seal(s.key, ragModelAAD(kind), []byte(in.APIKey))
			if err != nil {
				return fmt.Errorf("加密知识库 %s 凭据失败：%w", kind, err)
			}
			hint = crypto.MaskCredential(in.APIKey)
			toWrite[p+"apiKeyCt"] = base64.StdEncoding.EncodeToString(ct)
			toWrite[p+"apiKeyNonce"] = base64.StdEncoding.EncodeToString(nonce)
			toWrite[p+"apiKeyHint"] = hint
			keySet = true
		}

		for k, v := range toWrite {
			if _, err := tx.ExecContext(ctx,
				"INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
				k, v); err != nil {
				return err
			}
		}

		if kind == model.RAGModelEmbedding {
			curModel, hasVec, err := currentRAGIndexModelTx(ctx, tx)
			if err != nil {
				return err
			}
			switch {
			case curModel != "" && curModel != normModel:
				// 模型名发生变化：旧向量全部作废，保留 rag_chunks 等待重新索引（FR-243、data-model 2.5.1）。
				inv, err := invalidateRAGVectorsTx(ctx, tx, normModel)
				if err != nil {
					return err
				}
				invalidated = inv || hasVec
			case curModel == "":
				// 首次配置嵌入模型：写入新模型名，若残留旧向量一并清理。
				if hasVec {
					inv, err := invalidateRAGVectorsTx(ctx, tx, normModel)
					if err != nil {
						return err
					}
					invalidated = inv
				} else {
					if _, err := tx.ExecContext(ctx,
						"UPDATE rag_index_state SET model = ?, dim = 0, slot_count = 0, built_at = 0 WHERE id = 1",
						normModel); err != nil {
						return err
					}
				}
			}
		}

		view = model.RAGModelConfigView{
			BaseURL:    normBase,
			Model:      normModel,
			KeySet:     keySet,
			KeyHint:    hint,
			Configured: true,
		}
		return nil
	})
	if err != nil {
		return model.RAGModelConfigView{}, false, err
	}
	return view, invalidated, nil
}

func (s *Store) readSettingsKeys(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	args := make([]any, len(keys))
	holders := make([]string, len(keys))
	for i, k := range keys {
		args[i] = k
		holders[i] = "?"
	}
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM settings WHERE key IN ("+strings.Join(holders, ",")+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func readSettingsKeysTx(ctx context.Context, tx *sql.Tx, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	args := make([]any, len(keys))
	holders := make([]string, len(keys))
	for i, k := range keys {
		args[i] = k
		holders[i] = "?"
	}
	rows, err := tx.QueryContext(ctx, "SELECT key, value FROM settings WHERE key IN ("+strings.Join(holders, ",")+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}
