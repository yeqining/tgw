// Package config 解析运行参数。目前只有数据目录。
package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvDataDir 是指定数据目录的环境变量名。
const EnvDataDir = "TGW_DATA_DIR"

// DefaultDataDir 是没有指定时的数据目录。
const DefaultDataDir = "./data"

// Config 是进程级的运行参数。监听地址不在这里，它属于看板可修改的设置。
type Config struct {
	DataDir string
}

// ResolveDataDir 依次取命令行参数、环境变量 TGW_DATA_DIR、默认值 ./data，
// 转成绝对路径并确保目录存在（规格 FR-035 要求运行数据落在本机）。
func ResolveDataDir(flagValue string) (string, error) {
	v := flagValue
	if v == "" {
		v = os.Getenv(EnvDataDir)
	}
	if v == "" {
		v = DefaultDataDir
	}
	abs, err := filepath.Abs(v)
	if err != nil {
		return "", fmt.Errorf("解析数据目录失败：%w", err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", fmt.Errorf("创建数据目录失败：%w", err)
	}
	return abs, nil
}
