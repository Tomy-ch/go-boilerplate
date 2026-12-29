// Package main は、タグ名から次のリリースバージョンの候補を求めるツール。
//
//	semver <version> <patch|minor|major>    繰り上げた版を vX.Y.Z で標準出力へ 1 行で出す
package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const (
	bumpPatch = "patch"
	bumpMinor = "minor"
	bumpMajor = "major"

	// componentBits は、版の各桁に許すビット数。uint64 より 1 小さくし、繰り上げても桁があふれないようにする。
	componentBits = 63
)

var (
	// versionPattern は、受け付ける版の形式。先頭ゼロの桁とプレリリースは対象外。
	versionPattern = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)
	// errVersionRequired は、版が渡されなかったことを表す。
	errVersionRequired = xerrors.New("version is required")
	// errBumpType は、繰り上げの単位が無いか、知らない値であることを表す。
	errBumpType = xerrors.New("type must be patch | minor | major")
	// errVersionFormat は、版の形式が違うことを表す。
	errVersionFormat = xerrors.New("version must be in the format X.Y.Z (optional leading 'v')")
)

// version は、リリースの版。
type version struct {
	major, minor, patch uint64
}

func main() {
	log.SetFlags(0)

	if err := run(os.Args[1:], os.Stdout); err != nil {
		log.Fatal(err)
	}
}

// run は、args の版を繰り上げて out へ 1 行で書き出します。3 つ目より後の引数は無視します。
func run(args []string, out io.Writer) error {
	raw, bump, err := parseArgs(args)
	if err != nil {
		return err
	}

	current, err := parseVersion(raw)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(out, current.next(bump))

	return err
}

// parseArgs は、引数から版と繰り上げの単位を取り出します。両方に誤りがあれば、版の不足を先に報告します。
func parseArgs(args []string) (string, string, error) {
	var raw, bump string
	if len(args) > 0 {
		raw = args[0]
	}
	if len(args) > 1 {
		bump = args[1]
	}

	if raw == "" {
		return "", "", errVersionRequired
	}
	if !isBumpType(bump) {
		return "", "", errBumpType
	}

	return raw, bump, nil
}

// isBumpType は、value が繰り上げの単位かを返します。
func isBumpType(value string) bool {
	return value == bumpPatch || value == bumpMinor || value == bumpMajor
}

// parseVersion は、X.Y.Z 形式の版を読み取ります。先頭に v が 1 つ付いていても受け付けます。
func parseVersion(raw string) (version, error) {
	matched := versionPattern.FindStringSubmatch(strings.TrimPrefix(raw, "v"))
	if matched == nil {
		return version{}, errVersionFormat
	}

	var components [3]uint64

	for i, digits := range matched[1:] {
		component, err := strconv.ParseUint(digits, 10, componentBits)
		if err != nil {
			return version{}, xerrors.Wrap(errVersionFormat, digits)
		}

		components[i] = component
	}

	return version{major: components[0], minor: components[1], patch: components[2]}, nil
}

// String は、版を vX.Y.Z の形で返します。
func (v version) String() string {
	return fmt.Sprintf("v%d.%d.%d", v.major, v.minor, v.patch)
}

// next は、bump の単位で 1 つ繰り上げた版を返します。繰り上げた桁より下は 0 に戻ります。
// bump は isBumpType が認める値でなければなりません。
func (v version) next(bump string) version {
	switch bump {
	case bumpMajor:
		return version{major: v.major + 1}
	case bumpMinor:
		return version{major: v.major, minor: v.minor + 1}
	default:
		return version{major: v.major, minor: v.minor, patch: v.patch + 1}
	}
}
