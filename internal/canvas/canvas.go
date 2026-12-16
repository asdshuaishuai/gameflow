// Package canvas 实现画布子系统的数据契约与校验（docs/04 §1）。
//
// 三条硬约束（都来自旧原型的实证缺陷）：
//  1. **语义与布局分离**：boards/ 只有语义（节点/边/引用），editor/ 只有坐标。
//     agent 改语义不破坏排版；用户拖动不产生语义变更（因此不触发下游 stale）。
//  2. **ID 用 ULID，永不复用**：旧原型用 len(nodes)+1，删节点后 ID 复用导致边指向错误。
//  3. **引用完整性**：边必须指向存在的节点；节点 upstream 也必须存在。
package canvas

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// SchemaVersion 是画布的契约版本。
const SchemaVersion = 1

// NodeType 是允许的节点类型（docs/04 §1.3 的表格）。
type NodeType string

const (
	NodeImage    NodeType = "image"
	NodeMedia    NodeType = "media"
	NodeShot     NodeType = "shot"
	NodeNote     NodeType = "note"
	NodeParam    NodeType = "param"
	NodeDoc      NodeType = "doc"
	NodeFrameSeq NodeType = "frame_seq"
)

// requiredRef 声明哪些类型必须有 ref。
var requiredRef = map[NodeType]bool{
	NodeImage: true, NodeMedia: true, NodeParam: true, NodeDoc: true, NodeFrameSeq: true,
}

// Node 是画布上的一个语义节点（**不含坐标**）。
type Node struct {
	ID       string         `json:"id"`
	Type     NodeType       `json:"type"`
	Title    string         `json:"title"`
	Ref      string         `json:"ref,omitempty"`
	Recipe   string         `json:"recipe,omitempty"`
	Text     string         `json:"text,omitempty"`
	Upstream []string       `json:"upstream,omitempty"`
	Tags     []string       `json:"tags,omitempty"`
	Meta     map[string]any `json:"meta,omitempty"`
	// LastGeneratedFrom 记录"生成这个节点时上游的指纹"，用于陈旧传播。
	LastGeneratedFrom map[string]string `json:"lastGeneratedFrom,omitempty"`
}

// Edge 是一条有向边。
type Edge struct {
	ID    string `json:"id"`
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
}

// Board 是一个画板的语义文档。
type Board struct {
	SchemaVersionValue int64  `json:"schemaVersion"`
	RevisionValue      int64  `json:"revision"`
	ID                 string `json:"id"`
	Title              string `json:"title"`
	Nodes              []Node `json:"nodes"`
	Edges              []Edge `json:"edges"`
}

func (b *Board) SchemaVersion() int64 { return b.SchemaVersionValue }
func (b *Board) Revision() int64      { return b.RevisionValue }
func (b *Board) SetRevision(v int64)  { b.RevisionValue = v }

// 布局（UI 独占写入；语义层完全不关心）。
type LayoutNode struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width,omitempty"`
	Height float64 `json:"height,omitempty"`
}

type Viewport struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Zoom float64 `json:"zoom"`
}

type Layout struct {
	SchemaVersionValue int64                 `json:"schemaVersion"`
	RevisionValue      int64                 `json:"revision"`
	BoardID            string                `json:"boardId"`
	Nodes              map[string]LayoutNode `json:"nodes"`
	Viewport           Viewport              `json:"viewport"`
}

func (l *Layout) SchemaVersion() int64 { return l.SchemaVersionValue }
func (l *Layout) Revision() int64      { return l.RevisionValue }
func (l *Layout) SetRevision(v int64)  { l.RevisionValue = v }

// ulidish 校验 ULID 形态（26 位 Crockford base32）。不引入依赖，只做形态检查。
var ulidRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// Validate 校验整个画板。返回的错误用 "；" 连接，便于一次报全所有问题。
func Validate(b *Board) error {
	var problems []string

	if b.SchemaVersionValue != SchemaVersion {
		problems = append(problems, fmt.Sprintf("不支持的 schemaVersion %d", b.SchemaVersionValue))
	}
	if strings.TrimSpace(b.ID) == "" {
		problems = append(problems, "缺少画板 id")
	}

	byID := map[string]*Node{}
	for i := range b.Nodes {
		n := &b.Nodes[i]
		if !ulidRe.MatchString(n.ID) {
			problems = append(problems, fmt.Sprintf("第 %d 个节点 id 不是 ULID: %q", i+1, n.ID))
		}
		if _, dup := byID[n.ID]; dup {
			problems = append(problems, "节点 id 重复: "+n.ID)
		}
		byID[n.ID] = n

		switch n.Type {
		case NodeImage, NodeMedia, NodeShot, NodeNote, NodeParam, NodeDoc, NodeFrameSeq:
		default:
			problems = append(problems, fmt.Sprintf("节点 %s 的类型非法: %q", n.ID, n.Type))
		}
		if requiredRef[n.Type] && strings.TrimSpace(n.Ref) == "" {
			problems = append(problems, fmt.Sprintf("节点 %s（%s）缺少 ref", n.ID, n.Type))
		}
		if n.Type == NodeNote && strings.TrimSpace(n.Text) == "" {
			problems = append(problems, fmt.Sprintf("节点 %s（note）缺少 text", n.ID))
		}
	}

	// 边引用必须存在
	for i, e := range b.Edges {
		if !ulidRe.MatchString(e.ID) {
			problems = append(problems, fmt.Sprintf("第 %d 条边 id 不是 ULID: %q", i+1, e.ID))
		}
		if _, ok := byID[e.From]; !ok {
			problems = append(problems, fmt.Sprintf("边 %s 的 from 指向不存在的节点 %s", e.ID, e.From))
		}
		if _, ok := byID[e.To]; !ok {
			problems = append(problems, fmt.Sprintf("边 %s 的 to 指向不存在的节点 %s", e.ID, e.To))
		}
	}

	// upstream 引用必须存在（陈旧传播依赖它）
	for _, n := range b.Nodes {
		for _, up := range n.Upstream {
			if up == n.ID {
				problems = append(problems, fmt.Sprintf("节点 %s 的 upstream 指向自己", n.ID))
				continue
			}
			if _, ok := byID[up]; !ok {
				problems = append(problems, fmt.Sprintf("节点 %s 的 upstream 指向不存在的节点 %s", n.ID, up))
			}
		}
	}

	if len(problems) > 0 {
		return errors.New("画布校验失败：" + strings.Join(problems, "；"))
	}
	return nil
}

// —— 陈旧传播（docs/04 §1.4）——

// StaleNode 是一个"上游已变更"的节点。
type StaleNode struct {
	NodeID  string   `json:"nodeId"`
	Title   string   `json:"title"`
	Changed []string `json:"changedUpstreams"`
	Detail  string   `json:"detail,omitempty"`
}

// Fingerprint 计算节点内容的指纹：ref 文件内容 + 语义字段。
//
// 只对 ref 指向的**文件**做内容哈希；文件不存在时用 ref 字符串本身参与计算
// （缺失也是一种状态，不能让指纹变成空）。
func (b *Board) Fingerprint(root string, node *Node) (string, error) {
	h := sha256.New()
	fmt.Fprintf(h, "type:%s\n", node.Type)
	fmt.Fprintf(h, "title:%s\n", node.Title)
	fmt.Fprintf(h, "ref:%s\n", node.Ref)
	fmt.Fprintf(h, "text:%s\n", node.Text)
	if node.Ref != "" {
		full := filepath.Join(root, filepath.FromSlash(strings.SplitN(node.Ref, "#", 2)[0]))
		if data, err := os.ReadFile(full); err == nil {
			h.Write(data)
		} else {
			h.Write([]byte("<missing>"))
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// StaleNodes 找出所有"上游指纹与记录不符"的节点。
//
// 语义：节点 B 的 upstream 里有 A；B.lastGeneratedFrom[A] 记录生成时的 A 指纹。
// 若 A 现在指纹 ≠ 记录值 → B stale。没有记录（从未生成过）不算 stale。
func StaleNodes(root string, b *Board) ([]StaleNode, error) {
	byID := map[string]*Node{}
	for i := range b.Nodes {
		byID[b.Nodes[i].ID] = &b.Nodes[i]
	}

	var out []StaleNode
	for i := range b.Nodes {
		n := &b.Nodes[i]
		if len(n.Upstream) == 0 || len(n.LastGeneratedFrom) == 0 {
			continue
		}
		var changed []string
		for _, up := range n.Upstream {
			un, ok := byID[up]
			if !ok {
				continue // 引用完整性问题由 Validate 报
			}
			recorded, had := n.LastGeneratedFrom[up]
			if !had {
				continue
			}
			cur, err := b.Fingerprint(root, un)
			if err != nil {
				return nil, err
			}
			if cur != recorded {
				changed = append(changed, up)
			}
		}
		if len(changed) > 0 {
			sort.Strings(changed)
			out = append(out, StaleNode{
				NodeID: n.ID, Title: n.Title, Changed: changed,
				Detail: fmt.Sprintf("%d 个上游节点内容已变更", len(changed)),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out, nil
}

// CheckReferences 额外校验 ref 指向的文件是否存在（只用于 L0 检查，不阻塞编辑）。
func CheckReferences(root string, b *Board) []string {
	var missing []string
	seen := map[string]bool{}
	for _, n := range b.Nodes {
		if n.Ref == "" {
			continue
		}
		path := strings.SplitN(n.Ref, "#", 2)[0]
		if seen[path] {
			continue
		}
		seen[path] = true
		full := filepath.Join(root, filepath.FromSlash(path))
		if _, err := os.Stat(full); err != nil {
			missing = append(missing, n.ID+" → "+path)
		}
	}
	sort.Strings(missing)
	return missing
}

// —— 路径约定 ——

// BoardDocID 返回语义文件的路径：canvas/boards/<id>.json
func BoardDocID(boardID string) string {
	return "canvas/boards/" + boardID + ".json"
}

// LayoutDocID 返回布局文件的路径：canvas/editor/<id>.json
func LayoutDocID(boardID string) string {
	return "canvas/editor/" + boardID + ".json"
}

// DiskLayout 便于 UI 一次拿到"语义 + 布局"（合并是纯函数，不改磁盘）。
type Combined struct {
	Board    *Board      `json:"board"`
	Layout   *Layout     `json:"layout"`
	Stale    []StaleNode `json:"stale,omitempty"`
	Missing  []string    `json:"missingRefs,omitempty"`
	Problems []string    `json:"problems,omitempty"`
}

// Combine 合并语义与布局；布局缺失不算错误（UI 会自动排版）。
func Combine(root string, b *Board, l *Layout) Combined {
	// 归一化空切片：nil 会被序列化成 JSON `null`，
	// 而前端对 `nodes`/`edges` 直接 `.length`、`.map`——null 会让整个界面白屏。
	// 空画板应该是 `[]` 而不是 `null`（实测踩到，排查代价很高）。
	if b.Nodes == nil {
		b.Nodes = []Node{}
	}
	if b.Edges == nil {
		b.Edges = []Edge{}
	}
	out := Combined{Board: b, Layout: l}
	if l == nil {
		out.Layout = &Layout{
			SchemaVersionValue: SchemaVersion,
			BoardID:            b.ID,
			Nodes:              map[string]LayoutNode{},
			Viewport:           Viewport{Zoom: 1},
		}
		out.Problems = append(out.Problems, "布局文件缺失，已使用默认排版")
	}
	if stale, err := StaleNodes(root, b); err == nil {
		out.Stale = stale
	} else {
		out.Problems = append(out.Problems, "陈旧检测失败: "+err.Error())
	}
	out.Missing = CheckReferences(root, b)
	return out
}

// 编译期确保可 JSON 往返（Diagnostics 用）。
