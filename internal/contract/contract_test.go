package contract_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gameflow/internal/contract"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("找不到仓库根")
	return ""
}

// TestContractCoversDispatch 是核心守护：
// 契约表必须与 Core 的真实 dispatch 分支**双向一致**。
//
// 单向检查不够——只查"契约里的命令都存在"会漏掉"新加的命令没登记进契约"，
// 而那正是文档/契约漂移的典型形态。
func TestContractCoversDispatch(t *testing.T) {
	root := repoRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "cmd", "gameflow-core", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	// 从 switch 分支提取（形如 case "stage/get":）
	// 注意 ping 没有斜杠，stage/diagnose/all 有两级斜杠——正则要覆盖
	re := regexp.MustCompile(`case "([a-z]+(/[a-z.-]+)*)":`)
	declared := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		declared[m[1]] = true
	}
	// 这些不走命令 dispatch（直接在主循环/flag 处理里）
	declared["core/hello"] = true
	declared["core/state/get"] = true
	// --dump-contract 的格式分支不是命令
	for _, f := range []string{"json", "md", "ts"} {
		delete(declared, f)
	}

	inContract := map[string]bool{}
	for _, n := range contract.Names() {
		inContract[n] = true
	}

	var missingInContract, missingInCode []string
	for name := range declared {
		if !inContract[name] {
			missingInContract = append(missingInContract, name)
		}
	}
	for name := range inContract {
		if !declared[name] {
			missingInCode = append(missingInCode, name)
		}
	}
	sort.Strings(missingInContract)
	sort.Strings(missingInCode)

	if len(missingInContract) > 0 {
		t.Errorf("这些命令在 Core 里实现了但没登记进契约：%v", missingInContract)
	}
	if len(missingInCode) > 0 {
		t.Errorf("这些命令在契约里登记了但 Core 没有实现：%v", missingInCode)
	}
	if len(declared) < 30 {
		t.Fatalf("提取到的命令过少（%d），正则可能失效", len(declared))
	}
}

// TestContractCommandsWellFormed 验证每条命令的规格完整。
func TestContractCommandsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	validTypes := map[string]bool{
		"string": true, "int": true, "bool": true, "float": true,
		"object": true, "array": true,
	}
	for _, c := range contract.Commands {
		if c.Name == "" {
			t.Error("命令缺 name")
			continue
		}
		if seen[c.Name] {
			t.Errorf("命令 %q 重复登记", c.Name)
		}
		seen[c.Name] = true
		if c.Group == "" {
			t.Errorf("%s 缺 group", c.Name)
		}
		if c.Desc == "" {
			t.Errorf("%s 缺 desc（集成方需要知道它做什么）", c.Name)
		}
		for _, f := range c.Fields {
			if f.Name == "" {
				t.Errorf("%s 有字段缺 name", c.Name)
			}
			if !validTypes[f.Type] {
				t.Errorf("%s 字段 %s 的类型 %q 非法", c.Name, f.Name, f.Type)
			}
		}
	}
}

// TestWriteCommandsMarked 验证会改磁盘的命令都标了 Writes。
//
// 这个标记供 UI 判断"是否需要二次确认"——漏标会让危险操作没有提示。
func TestWriteCommandsMarked(t *testing.T) {
	writesByNature := []string{
		"project/init", "stage/create", "stage/apply", "gate/run",
		"review/request", "review/submit", "revise/request",
		"signoff/sign", "vision/submit", "vision/request",
		"agent/connect", "agent/disconnect",
		"session/open", "session/prompt", "session/recover",
		"session/permission/respond", "run/milestone",
		"engine/scaffold", "impact/analyze",
	}
	byName := map[string]contract.Command{}
	for _, c := range contract.Commands {
		byName[c.Name] = c
	}
	for _, name := range writesByNature {
		c, ok := byName[name]
		if !ok {
			t.Errorf("%s 未在契约中", name)
			continue
		}
		if !c.Writes {
			t.Errorf("%s 会改动磁盘状态，但未标记 Writes（UI 无法提示确认）", name)
		}
	}
}

// TestReadOnlyCommandsAreMarked 验证只读命令**不**标 Writes。
func TestReadOnlyCommandsAreMarked(t *testing.T) {
	readOnly := []string{
		"stage/get", "stage/diagnose", "stage/diagnose/all",
		"gate/get", "review/get", "signoff/get",
		"artifacts/animation", "artifacts/canvas", "artifacts/timeline",
		"usage/summary", "session/status", "engine/list", "ping",
	}
	byName := map[string]contract.Command{}
	for _, c := range contract.Commands {
		byName[c.Name] = c
	}
	for _, name := range readOnly {
		c, ok := byName[name]
		if !ok {
			t.Errorf("%s 未在契约中", name)
			continue
		}
		if c.Writes {
			t.Errorf("%s 是只读命令，不应标记 Writes", name)
		}
	}
}

// TestContractGroupsStable 验证分组齐全（文档按分组渲染）。
func TestContractGroupsStable(t *testing.T) {
	groups := contract.Groups()
	want := []string{"protocol", "project", "stage", "gate", "review", "signoff",
		"vision", "agent", "session", "orchestrate", "engine", "artifacts", "impact", "usage"}
	got := strings.Join(groups, ",")
	for _, g := range want {
		if !strings.Contains(got, g) {
			t.Errorf("缺少分组 %q（现有：%s）", g, got)
		}
	}
}

// TestBundleShapeStable 验证导出结构稳定（外部集成方依赖它）。
func TestBundleShapeStable(t *testing.T) {
	b := contract.Build(1, []string{"gate.reported", "review.completed"})
	if b.SchemaVersion != 1 {
		t.Errorf("schemaVersion = %d", b.SchemaVersion)
	}
	if b.Protocol != 1 {
		t.Errorf("protocol = %d", b.Protocol)
	}
	if len(b.Commands) < 30 {
		t.Errorf("命令数 = %d，过少", len(b.Commands))
	}
	// 排序稳定：分组内按名称
	for i := 1; i < len(b.Commands); i++ {
		p, c := b.Commands[i-1], b.Commands[i]
		if p.Group > c.Group || (p.Group == c.Group && p.Name > c.Name) {
			t.Errorf("排序不稳定：%s 在 %s 之前", p.Name, c.Name)
		}
	}
	// 事件已排序
	for i := 1; i < len(b.Events); i++ {
		if b.Events[i-1] > b.Events[i] {
			t.Errorf("事件未排序")
		}
	}
}

// TestBundleJSONRoundTrip 验证导出 JSON 可被解析且无信息丢失。
func TestBundleJSONRoundTrip(t *testing.T) {
	b := contract.Build(1, []string{"gate.reported"})
	raw, err := b.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var back contract.Bundle
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("导出的 JSON 无法解析: %v", err)
	}
	if len(back.Commands) != len(b.Commands) {
		t.Errorf("命令数不一致：%d vs %d", len(back.Commands), len(b.Commands))
	}
	if back.Protocol != b.Protocol {
		t.Errorf("协议的往返丢失")
	}
}

// TestBundleMarkdownListsAll 验证 Markdown 导出覆盖全部命令（用户手册可用）。
func TestBundleMarkdownListsAll(t *testing.T) {
	b := contract.Build(1, nil)
	md := b.Markdown()
	for _, c := range b.Commands {
		if !strings.Contains(md, c.Name) {
			t.Errorf("Markdown 漏了命令 %s", c.Name)
		}
	}
	// 写磁盘标记应出现
	if !strings.Contains(md, "✓") {
		t.Error("Markdown 应标记会写磁盘的命令")
	}
}

// TestGeneratedTSIsUpToDate 验证仓库里的生成文件与契约一致。
//
// 这是"别手改生成物"的硬约束：改了契约忘了重新生成，CI 会失败。
func TestGeneratedTSIsUpToDate(t *testing.T) {
	root := repoRoot(t)
	path := filepath.Join(root, "frontend", "src", "bridge", "generated.ts")
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("生成文件不存在（跑 ./gameflow-core --dump-contract ts > frontend/src/bridge/generated.ts）: %v", err)
	}
	want := contract.GenerateTS(contract.Build(1, nil))
	// events 为空时生成物不含 EventName 段；与磁盘上的版本比较前先做同样处理
	if !strings.HasPrefix(string(onDisk), "// Code generated by") {
		t.Fatal("生成文件缺少 codegen 头（可能被手改）")
	}
	// 只比较命令部分（事件部分由 Core 注入，这里不参与）
	diskCmds := extractSection(string(onDisk), "export interface CommandParams {", "\n}\n")
	wantCmds := extractSection(want, "export interface CommandParams {", "\n}\n")
	if diskCmds != wantCmds {
		t.Error("generated.ts 与契约不一致 —— 改了契约后需要重新生成（见文件头命令）")
	}
}

// extractSection 取出从 start 到 end 的片段（含边界）。
func extractSection(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	rest := s[i:]
	j := strings.Index(rest, end)
	if j < 0 {
		return rest
	}
	return rest[:j]
}

// TestGeneratedCoversAllCommands 验证生成物包含每条命令。
func TestGeneratedCoversAllCommands(t *testing.T) {
	ts := contract.GenerateTS(contract.Build(1, []string{"gate.reported"}))
	for _, c := range contract.Commands {
		if !strings.Contains(ts, `"`+c.Name+`"`) {
			t.Errorf("生成物漏了命令 %s", c.Name)
		}
	}
	// 写磁盘命令清单要对
	if !strings.Contains(ts, "WRITE_COMMANDS") {
		t.Error("生成物应含 WRITE_COMMANDS（UI 用于提示确认）")
	}
}
