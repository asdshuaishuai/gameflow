// Package version 集中管理版本与构建元信息。
//
// 为什么单独成包：版本号需要同时出现在 Core 的 hello 响应、MCP 工具握手、
// 构建产物名、以及崩溃日志里。分散写死会导致"版本对不上"的经典问题。
//
// 构建时通过 -ldflags 注入：
//
//	go build -ldflags "-X gameflow/internal/version.Version=1.2.3 \
//	                   -X gameflow/internal/version.Commit=$(git rev-parse --short HEAD) \
//	                   -X gameflow/internal/version.BuildTime=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
package version

import (
	"fmt"
	"runtime"
	"strings"
)

// 这些变量由 -ldflags 注入；未注入时保留开发默认值。
var (
	// Version 是语义化版本号（如 "0.1.0"）。
	Version = "0.1.0-dev"
	// Commit 是 git 提交短哈希。
	Commit = "unknown"
	// BuildTime 是构建时间（UTC RFC3339）。
	BuildTime = "unknown"
)

// Info 是完整的构建信息。
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"buildTime"`
	GoVersion string `json:"goVersion"`
	Platform  string `json:"platform"`
}

// Get 返回当前构建信息。
func Get() Info {
	return Info{
		Version:   Version,
		Commit:    Commit,
		BuildTime: BuildTime,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
}

// String 返回单行可读形式（用于日志与 --version 输出）。
func (i Info) String() string {
	parts := []string{i.Version}
	if i.Commit != "" && i.Commit != "unknown" {
		parts = append(parts, "commit "+i.Commit)
	}
	if i.BuildTime != "" && i.BuildTime != "unknown" {
		parts = append(parts, "built "+i.BuildTime)
	}
	parts = append(parts, i.GoVersion, i.Platform)
	return strings.Join(parts, " · ")
}

// IsDev 判断是否为未注入的开发构建。
func (i Info) IsDev() bool {
	return strings.HasSuffix(i.Version, "-dev") || i.Commit == "unknown"
}

// ArtifactName 返回构建产物名（如 gameflow-core-0.1.0-linux-amd64）。
func (i Info) ArtifactName(base string) string {
	v := strings.ReplaceAll(i.Version, "/", "-")
	return fmt.Sprintf("%s-%s-%s-%s", base, v, runtime.GOOS, runtime.GOARCH)
}
