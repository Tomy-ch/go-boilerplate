package workflow

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

// yaml.v3 はマップを、キーと値が交互に並ぶ列で持つ。
const pairSize = 2

var (
	errDocuments    = xerrors.New("YAML の文書が 1 つではありません")
	errMergeKey     = xerrors.New("GitHub Actions が解釈しない `<<` が使われています")
	errDuplicateKey = xerrors.New("同じキーが 2 つ以上あります")

	// propertiesRe は、値の前に書ける別名の名前（&name）と型（!tag）に当たる。
	propertiesRe   = regexp.MustCompile(`^(?:[&!]\S*\s+)*`)
	doubleQuotedRe = regexp.MustCompile(`(?s)^"(?:[^"\\]|\\.)*"`)
)

// Node は YAML の値と、その位置を示す行（1 始まり）。ゼロ値は、値が無いことを表す。
type Node struct {
	Line int
	yaml *yaml.Node
}

// TextLine は値の 1 行と、それが書かれている行（1 始まり）。
type TextLine struct {
	Number int
	Text   string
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

	if err := checkKeys(&document); err != nil {
		return Node{}, err
	}

	// 自分自身を含む別名は、値へ展開して初めて誤りになる。
	var value any
	if err := document.Decode(&value); err != nil {
		return Node{}, xerrors.Wrap(err, "parse")
	}

	return newNode(document.Content[0]), nil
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

// Names は、マップならキー、列なら要素を、書かれた順に Text の形で返す。空でない単独の値なら、その値だけを返す。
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

// Scalars は、n の中にある単独の値を、キーも含めて現れる順に返す。別名は、使われた場所で指す先の値に置き換える。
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
// lines は元のファイルの全行。元の綴りから場所を決められなければ、値が始まる行を返す。
func (n Node) LineOf(lines []string, word *regexp.Regexp, nth int) int {
	start := n.yaml.Line
	source := strings.Join(lines[start-1:], "\n")

	runes := []rune(lines[start-1])
	from := len(string(runes[:min(n.yaml.Column-1, len(runes))]))
	from += len(propertiesRe.FindString(source[from:]))

	switch n.yaml.Style & (yaml.LiteralStyle | yaml.FoldedStyle | yaml.DoubleQuotedStyle) {
	case yaml.LiteralStyle, yaml.FoldedStyle:
		// `|` と `>` の行には値が無く、行末コメントが書かれていることがある。
		from += strings.Index(source[from:], "\n") + 1
	case yaml.DoubleQuotedStyle:
		// エスケープで書いた語は元の綴りに現れないので、数が合わなければ、どれが nth 番目か分からない。
		source = source[:from+len(doubleQuotedRe.FindString(source[from:]))]
		if len(word.FindAllString(source[from:], -1)) != len(word.FindAllString(n.yaml.Value, -1)) {
			return start
		}
	}

	matches := word.FindAllStringIndex(source[from:], -1)
	if nth >= len(matches) {
		return start
	}

	return start + strings.Count(source[:from+matches[nth][0]], "\n")
}

// TextLines は、値を行に分け、それぞれの元のファイルでの行と一緒に返す。
// `|` で書いた値のほかは、折り返しやエスケープで行がずれるので、値が始まる行を付ける。
func (n Node) TextLines() []TextLine {
	if n.Text() == "" {
		return nil
	}

	texts := strings.Split(n.Text(), "\n")
	lines := make([]TextLine, 0, len(texts))
	for i, text := range texts {
		number := n.yaml.Line
		if n.yaml.Style&yaml.LiteralStyle != 0 {
			number += 1 + i
		}
		lines = append(lines, TextLine{Number: number, Text: text})
	}

	return lines
}

type entry struct {
	key   Node
	value Node
}

func (n Node) entries() []entry {
	if n.yaml == nil || n.yaml.Kind != yaml.MappingNode {
		return nil
	}

	entries := make([]entry, 0, len(n.yaml.Content)/pairSize)
	for pair := range slices.Chunk(n.yaml.Content, pairSize) {
		entries = append(entries, entry{key: newNode(pair[0]), value: newNode(pair[1])})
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

// checkKeys は、n の中のすべてのマップから、GitHub が解釈しない `<<` と、同じキーの繰り返しを探す。
// 別名の指す先は書かれた場所で見るので、たどるのはキーだけでよい。
func checkKeys(n *yaml.Node) error {
	if n.Kind == yaml.MappingNode {
		seen := make(map[string]bool, len(n.Content)/pairSize)
		for pair := range slices.Chunk(n.Content, pairSize) {
			key := newNode(pair[0])
			if key.yaml.Tag == "!!merge" {
				return xerrors.Wrap(errMergeKey, fmt.Sprintf("%d 行目", pair[0].Line))
			}
			if key.yaml.Kind != yaml.ScalarNode {
				continue
			}
			if seen[key.yaml.Value] {
				return xerrors.Wrap(errDuplicateKey, fmt.Sprintf("%d 行目: %s", pair[0].Line, key.yaml.Value))
			}
			seen[key.yaml.Value] = true
		}
	}

	for _, child := range n.Content {
		if err := checkKeys(child); err != nil {
			return err
		}
	}

	return nil
}
