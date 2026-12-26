package workflow

import (
	"io"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

var (
	errDocuments = xerrors.New("YAML の文書が 1 つではありません")
	errMergeKey  = xerrors.New("GitHub Actions が解釈しない `<<` が使われています")
)

// Node は YAML の値と、それが書かれている行（1 始まり）。ゼロ値は、値が無いことを表す。
type Node struct {
	Line int
	yaml *yaml.Node
}

// parseDocument は、YAML の文書を 1 つだけ持つ source を読む。
func parseDocument(source string) (Node, error) {
	decoder := yaml.NewDecoder(strings.NewReader(source))

	var document yaml.Node
	if err := decoder.Decode(&document); xerrors.Is(err, io.EOF) {
		return Node{}, errDocuments
	} else if err != nil {
		return Node{}, xerrors.Wrap(err, "parse")
	}

	var next yaml.Node
	if err := decoder.Decode(&next); err == nil {
		return Node{}, errDocuments
	} else if !xerrors.Is(err, io.EOF) {
		return Node{}, xerrors.Wrap(err, "parse")
	}

	// 同じキーの繰り返しや自分自身を含む別名は、値へ展開して初めて誤りになる。
	var value any
	if err := document.Decode(&value); err != nil {
		return Node{}, xerrors.Wrap(err, "parse")
	}

	root := newNode(document.Content[0])
	if root.hasMergeKey() {
		return Node{}, errMergeKey
	}

	return root, nil
}

// newNode は、別名を指す先へ置き換えて Node にする。
func newNode(n *yaml.Node) Node {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}

	return Node{Line: n.Line, yaml: n}
}

// Exists は、値が書かれているかを返す。キーだけがあって値が空なら false。
func (n Node) Exists() bool {
	return n.yaml != nil && n.yaml.Tag != "!!null"
}

// Text は、引用符、折り返し、行末コメントを解釈した後の値を返す。単独の値でなければ空文字列。
func (n Node) Text() string {
	if !n.Exists() || n.yaml.Kind != yaml.ScalarNode {
		return ""
	}

	return n.yaml.Value
}

// Field は、マップの key の値を返す。Line はキーの行。key が無いときも、n がマップでないときもゼロ値を返す。
func (n Node) Field(key string) Node {
	for _, e := range n.entries() {
		if e.key.Text() == key {
			return Node{Line: e.key.Line, yaml: e.value.yaml}
		}
	}

	return Node{}
}

// Names は、マップならキー、列なら要素、単独の値ならその値を、書かれた順に返す。
func (n Node) Names() []string {
	var names []string
	for _, e := range n.entries() {
		names = append(names, e.key.Text())
	}
	for _, item := range n.items() {
		names = append(names, item.Text())
	}
	if text := n.Text(); text != "" {
		names = append(names, text)
	}

	return names
}

// Scalars は、n の中にある単独の値を、キーも含めて書かれた順に返す。
func (n Node) Scalars() []Node {
	if n.yaml == nil {
		return nil
	}
	if n.yaml.Kind == yaml.ScalarNode {
		return []Node{n}
	}

	var scalars []Node
	for _, child := range n.yaml.Content {
		scalars = append(scalars, newNode(child).Scalars()...)
	}

	return scalars
}

// LineOf は、値の中で nth 番目（0 始まり）に word へ当たる箇所が、元のファイルの何行目かを返す。
// lines は元のファイルの全行。見つからなければ、値が始まる行を返す。
func (n Node) LineOf(lines []string, word *regexp.Regexp, nth int) int {
	start, column := n.yaml.Line, n.yaml.Column
	// `|` と `>` の行には値が無く、行末コメントが書かれていることがある。
	if n.yaml.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		start, column = start+1, 1
	}

	for number := start; number <= len(lines); number++ {
		text := lines[number-1]
		if number == start {
			runes := []rune(text)
			text = string(runes[min(column-1, len(runes)):])
		}

		count := len(word.FindAllStringIndex(text, -1))
		if nth < count {
			return number
		}
		nth -= count
	}

	return n.yaml.Line
}

// entry はマップの 1 項目。
type entry struct {
	key   Node
	value Node
}

func (n Node) entries() []entry {
	if n.yaml == nil || n.yaml.Kind != yaml.MappingNode {
		return nil
	}

	entries := make([]entry, 0, len(n.yaml.Content)/2)
	for i := 0; i+1 < len(n.yaml.Content); i += 2 {
		entries = append(entries, entry{key: newNode(n.yaml.Content[i]), value: newNode(n.yaml.Content[i+1])})
	}

	return entries
}

func (n Node) items() []Node {
	if n.yaml == nil || n.yaml.Kind != yaml.SequenceNode {
		return nil
	}

	items := make([]Node, 0, len(n.yaml.Content))
	for _, item := range n.yaml.Content {
		items = append(items, newNode(item))
	}

	return items
}

func (n Node) hasMergeKey() bool {
	for _, scalar := range n.Scalars() {
		if scalar.yaml.Tag == "!!merge" {
			return true
		}
	}

	return false
}
