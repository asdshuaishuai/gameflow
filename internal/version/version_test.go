package version_test

import (
	"strings"
	"testing"

	"gameflow/internal/version"
)

// TestDefaultsAreDevBuild 验证未注入 ldflags 时标记为开发构建。
func TestDefaultsAreDevBuild(t *testing.T) {
	info := version.Get()
	if !info.IsDev() {
		t.Errorf("默认应为开发构建: %+v", info)
	}
	if info.Version == "" {
		t.Error("版本号不能为空")
	}
	if info.GoVersion == "" || info.Platform == "" {
		t.Errorf("应包含运行时信息: %+v", info)
	}
}

// TestInjectedBuildIsNotDev 验证注入版本后不再是开发构建。
func TestInjectedBuildIsNotDev(t *testing.T) {
	oldV, oldC := version.Version, version.Commit
	defer func() { version.Version, version.Commit = oldV, oldC }()

	version.Version = "1.2.3"
	version.Commit = "abc1234"
	if version.Get().IsDev() {
		t.Error("注入版本+提交后不应是开发构建")
	}
	if !strings.Contains(version.Get().String(), "1.2.3") {
		t.Errorf("String 应含版本号: %s", version.Get().String())
	}
	if !strings.Contains(version.Get().String(), "abc1234") {
		t.Errorf("String 应含提交号: %s", version.Get().String())
	}
}

// TestArtifactName 验证产物命名可预测（用于发布脚本与下载链接）。
func TestArtifactName(t *testing.T) {
	oldV := version.Version
	defer func() { version.Version = oldV }()

	version.Version = "1.2.3"
	name := version.Get().ArtifactName("gameflow-core")
	for _, want := range []string{"gameflow-core", "1.2.3"} {
		if !strings.Contains(name, want) {
			t.Errorf("产物名应含 %q: %s", want, name)
		}
	}
	// 产物名不能含路径分隔符（版本号里可能有 /）
	version.Version = "1.2.3/rc1"
	if strings.Contains(version.Get().ArtifactName("x"), "1.2.3/rc1") {
		t.Error("版本号里的 / 必须被替换掉")
	}
}

// TestStringOmitsUnknown 验证未注入的信息不污染输出。
func TestStringOmitsUnknown(t *testing.T) {
	oldV, oldC, oldT := version.Version, version.Commit, version.BuildTime
	defer func() { version.Version, version.Commit, version.BuildTime = oldV, oldC, oldT }()

	version.Version = "0.0.1"
	version.Commit = "unknown"
	version.BuildTime = "unknown"
	s := version.Get().String()
	if strings.Contains(s, "unknown") {
		t.Errorf("未注入的字段不应出现在输出里: %s", s)
	}
}
