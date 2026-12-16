package contract

import (
	"encoding/json"
	"fmt"
	"sort"
)

// Bundle 是导出的完整契约（供外部集成方消费）。
type Bundle struct {
	SchemaVersion int       `json:"schemaVersion"`
	Protocol      int       `json:"protocolVersion"`
	Commands      []Command `json:"commands"`
	// Groups 是有序分组名（便于文档/UI 渲染时保持稳定顺序）。
	Groups []string `json:"groups"`
	// Events 是事件类型的封闭集（与 ipc 包一致，由调用方注入以避免依赖）。
	Events []string `json:"events,omitempty"`
}

// Build 组装导出用的契约。
//
// events 由调用方（Core）从 ipc 包传入——contract 包不依赖 ipc，
// 这样它可以在任何地方被引用而不引入循环。
func Build(protocolVersion int, events []string) Bundle {
	cmds := make([]Command, len(Commands))
	copy(cmds, Commands)
	// 按分组 + 名称排序，保证输出稳定（便于 diff 与快照测试）
	sort.SliceStable(cmds, func(i, j int) bool {
		if cmds[i].Group != cmds[j].Group {
			return cmds[i].Group < cmds[j].Group
		}
		return cmds[i].Name < cmds[j].Name
	})
	sortedEvents := append([]string(nil), events...)
	sort.Strings(sortedEvents)
	return Bundle{
		SchemaVersion: 1,
		Protocol:      protocolVersion,
		Commands:      cmds,
		Groups:        Groups(),
		Events:        sortedEvents,
	}
}

// JSON 序列化为人类可读的 JSON。
func (b Bundle) JSON() ([]byte, error) {
	return json.MarshalIndent(b, "", "  ")
}

// Markdown 渲染成文档表格（用户手册的命令速查可据此生成）。
func (b Bundle) Markdown() string {
	out := "| 分组 | 命令 | 说明 | 写磁盘 |\n|---|---|---|---|\n"
	for _, c := range b.Commands {
		w := ""
		if c.Writes {
			w = "✓"
		}
		out += fmt.Sprintf("| %s | `%s` | %s | %s |\n", c.Group, c.Name, c.Desc, w)
	}
	return out
}
