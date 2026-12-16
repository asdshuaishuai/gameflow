package engine

import (
	"os"
	"path/filepath"
)

// statFile 判断文件是否存在且是普通文件。
func statFile(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, os.ErrNotExist
	}
	return info, nil
}

// writeIfAbsent 写文件；文件已存在且 force=false 时返回 os.ErrExist。
//
// 这是脚手架的安全语义：**绝不静默覆盖 agent 已经写好的游戏代码**。
func writeIfAbsent(path string, content []byte, force bool) error {
	if !force {
		if _, err := os.Stat(path); err == nil {
			return os.ErrExist
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}
