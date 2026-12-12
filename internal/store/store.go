// Package store 是持久化层：一个 SQLite 文件，承载配置、阈值用量、调用记录与运行状态快照。
// 存储选型见 research.md D-3；检查与扣减的原子性依赖 D-8（单写事务）。
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // 纯 Go 的 SQLite 驱动，Windows 上不需要 C 编译器

	"tgw/internal/model"
)

var (
	// ErrNotFound 表示按主键找不到记录。
	ErrNotFound = errors.New("记录不存在")
	// ErrConflict 表示违反了唯一约束。
	ErrConflict = errors.New("名称已存在")
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Store 封装数据库连接与主密钥。
type Store struct {
	db    *sql.DB
	clock model.Clock
	key   []byte
}

// Open 打开（必要时创建）数据目录下的 tgw.db，并执行尚未应用的迁移。
// masterKey 是 internal/crypto 加载的主密钥，用于加解密上游凭据。
func Open(ctx context.Context, dataDir string, clock model.Clock, masterKey []byte) (*Store, error) {
	dsn := "file:" + filepath.ToSlash(filepath.Join(dataDir, "tgw.db")) +
		"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败：%w", err)
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: db, clock: clock, key: masterKey}
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("设置 WAL 模式失败：%w", err)
	}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// Now 返回当前墙钟的 Unix 毫秒。
func (s *Store) Now() int64 { return s.clock.Now() }

// Clock 返回存储层使用的时钟。
func (s *Store) Clock() model.Clock { return s.clock }

// Begin 开启一个写事务。DSN 里的 _txlock=immediate 使它以 BEGIN IMMEDIATE 开始。
func (s *Store) Begin(ctx context.Context) (*sql.Tx, error) { return s.db.BeginTx(ctx, nil) }

// DB 供需要自定义查询的聚合使用（统计、清理）。
func (s *Store) DB() *sql.DB { return s.db }

// mapErr 把驱动返回的唯一约束错误换成 ErrConflict。
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrConflict
	}
	return err
}

// InTx 在一个写事务里执行 fn：fn 出错或返回错误时回滚，否则提交。给需要把若干事务型方法
// （*Tx 方法）放进同一个事务的调用方用——例如调度器结束一次执行时要同时写执行记录、迁移任务、累计用量。
func (s *Store) InTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.Begin(ctx)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
