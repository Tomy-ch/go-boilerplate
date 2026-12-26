package main

import (
	"bytes"
	"fmt"
	"io"
	"slices"

	"gopkg.in/yaml.v3"

	"go-boilerplate/pkg/xerrors"
)

const (
	boolTag   = "!!bool"
	mergeTag  = "!!merge"
	stringTag = "!!str"

	// yaml.v3 はマップを、キーと値が交互に並ぶ列で持つ。
	pairSize = 2
)

var errManifestShape = xerrors.New("manifest の形が違います")

type field struct {
	key   string
	value *yaml.Node
}

// decodeDocument は body を 1 つの YAML 文書として読み、その根を返す。
func decodeDocument(body []byte) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(body))

	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if xerrors.Is(err, io.EOF) {
			return nil, xerrors.Wrap(errManifestShape, "中身がありません")
		}

		return nil, xerrors.Wrap(err, "parse manifest")
	}

	var rest yaml.Node
	switch err := decoder.Decode(&rest); {
	case err == nil:
		return nil, xerrors.Wrap(errManifestShape, "YAML の文書が 2 つ以上あります")
	case !xerrors.Is(err, io.EOF):
		return nil, xerrors.Wrap(err, "parse manifest")
	}

	return document.Content[0], nil
}

// resolved は、別名（*name）なら指している先を返す。
func resolved(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}

	return node
}

func shapeError(node *yaml.Node, at, problem string) error {
	return xerrors.Wrap(errManifestShape, fmt.Sprintf("%s（%d 行目）%s", at, node.Line, problem))
}

// mappingOf は、マップの項目を書かれた順に返す。
func mappingOf(node *yaml.Node, at string) ([]field, error) {
	mapping := resolved(node)
	if mapping.Kind != yaml.MappingNode {
		return nil, shapeError(node, at, "はマップである必要があります")
	}

	fields := make([]field, 0, len(mapping.Content)/pairSize)
	for pair := range slices.Chunk(mapping.Content, pairSize) {
		key := resolved(pair[0])
		if key.Kind != yaml.ScalarNode || key.Tag == mergeTag {
			return nil, shapeError(key, at, "のキーは文字列である必要があります")
		}
		if find(fields, key.Value) != nil {
			return nil, shapeError(key, at, "に同じキーが 2 つあります: "+key.Value)
		}
		fields = append(fields, field{key: key.Value, value: pair[1]})
	}

	return fields, nil
}

// find は、key の値を返す。無ければ nil を返す。
func find(fields []field, key string) *yaml.Node {
	for _, f := range fields {
		if f.key == key {
			return f.value
		}
	}

	return nil
}

func sequenceOf(node *yaml.Node, at string) ([]*yaml.Node, error) {
	sequence := resolved(node)
	if sequence.Kind != yaml.SequenceNode {
		return nil, shapeError(node, at, "は配列である必要があります")
	}

	return sequence.Content, nil
}

func stringOf(node *yaml.Node, at string) (string, error) {
	scalar := resolved(node)
	if scalar.Kind != yaml.ScalarNode || scalar.ShortTag() != stringTag {
		return "", shapeError(node, at, "は文字列である必要があります")
	}

	return scalar.Value, nil
}

func boolOf(node *yaml.Node, at string) (bool, error) {
	scalar := resolved(node)

	var value bool
	if scalar.ShortTag() != boolTag || scalar.Decode(&value) != nil {
		return false, shapeError(node, at, "は true か false である必要があります")
	}

	return value, nil
}

func stringsOf(node *yaml.Node, at string) ([]string, error) {
	items, err := sequenceOf(node, at)
	if err != nil {
		return nil, err
	}

	values := make([]string, 0, len(items))
	for i, item := range items {
		value, err := stringOf(item, indexed(at, i))
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}

	return values, nil
}

// requiredString は、必ず書かれているはずの文字列を返す。
func requiredString(parent *yaml.Node, fields []field, key, at string) (string, error) {
	value := find(fields, key)
	if value == nil {
		return "", shapeError(parent, at, "に "+key+" がありません")
	}

	return stringOf(value, at+"."+key)
}

func indexed(at string, index int) string {
	return fmt.Sprintf("%s[%d]", at, index)
}
