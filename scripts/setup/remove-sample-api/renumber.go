package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go-boilerplate/pkg/xerrors"
)

const migrationsDir = "database/migrations"

var (
	errMigrationName   = xerrors.New("マイグレーションの名前から番号を読み取れません")
	errMigrationTaken  = xerrors.New("番号を詰めた名前が、撤去するファイルと同じになります")
	errMigrationType   = xerrors.New("マイグレーションが通常のファイルではありません")
	errMigrationPair   = xerrors.New("同じ番号の up と down が 1 つずつ揃っていません")
	migrationFile      = regexp.MustCompile(`^([0-9]+)(_.+\.(up|down)\.sql)$`)
	migrationDirection = []string{"up", "down"}
)

// renumbering は、番号を詰めるマイグレーションの、元と先のパスと、印を落とした後の中身のハッシュ。
type renumbering struct {
	From   string `json:"from"`
	To     string `json:"to"`
	SHA256 string `json:"sha256"`
}

type migration struct {
	version   int
	digits    int
	direction string
	rel       string
	rest      string // 番号より後ろの名前
}

// planRenumbering は、撤去の後に残るマイグレーションを、並びを変えずに 1 から詰める計画を返す。
func planRenumbering(root string) ([]renumbering, error) {
	kept, err := keptMigrations(root)
	if err != nil {
		return nil, err
	}

	if err := ensurePaired(kept); err != nil {
		return nil, err
	}

	removed := registeredPaths()

	var plan []renumbering

	for i, item := range kept {
		to := path.Join(migrationsDir, fmt.Sprintf("%0*d%s", item.digits, i/len(migrationDirection)+1, item.rest))
		if to == item.rel {
			continue
		}

		if slices.Contains(removed, to) {
			return nil, xerrors.Wrap(errMigrationTaken, item.rel+" -> "+to)
		}

		content, err := fs.ReadFile(os.DirFS(root), item.rel)
		if err != nil {
			return nil, xerrors.Wrap(err, item.rel+" を読めません")
		}

		sum := sha256.Sum256(content)
		plan = append(plan, renumbering{From: item.rel, To: to, SHA256: hex.EncodeToString(sum[:])})
	}

	return plan, nil
}

// keptMigrations は、撤去の宣言に無いマイグレーションを番号の順に返す。置き場が無ければ空を返す。
func keptMigrations(root string) ([]migration, error) {
	entries, err := fs.ReadDir(os.DirFS(root), migrationsDir)
	if xerrors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, xerrors.Wrap(err, migrationsDir+" を読めません")
	}

	removed := registeredPaths()

	var kept []migration

	for _, entry := range entries {
		rel := path.Join(migrationsDir, entry.Name())
		if !strings.HasSuffix(rel, ".sql") || slices.Contains(removed, rel) {
			continue
		}

		// リンクを残すと、撤去で消えるファイルを指したままになり得る。
		if !entry.Type().IsRegular() {
			return nil, xerrors.Wrap(errMigrationType, rel)
		}

		item, err := parseMigration(rel)
		if err != nil {
			return nil, err
		}

		kept = append(kept, item)
	}

	slices.SortStableFunc(kept, func(a, b migration) int { return cmp.Compare(a.version, b.version) })

	return kept, nil
}

func parseMigration(rel string) (migration, error) {
	matched := migrationFile.FindStringSubmatch(path.Base(rel))
	if matched == nil {
		return migration{}, xerrors.Wrap(errMigrationName, rel)
	}

	version, err := strconv.Atoi(matched[1])
	if err != nil || version < 1 {
		return migration{}, xerrors.Wrap(errMigrationName, rel)
	}

	return migration{version: version, digits: len(matched[1]), direction: matched[3], rel: rel, rest: matched[2]}, nil
}

// ensurePaired は、どの番号も up と down を 1 つずつ持つことを確かめる。
func ensurePaired(kept []migration) error {
	found := map[int][]string{}
	for _, item := range kept {
		found[item.version] = append(found[item.version], item.direction)
	}

	for _, item := range kept {
		directions := found[item.version]
		if len(directions) != len(migrationDirection) || directions[0] == directions[1] {
			return xerrors.Wrap(errMigrationPair, item.rel)
		}
	}

	return nil
}

// renumber は、計画の順に名前を変える。番号の小さい順なので、まだ動かしていないファイルを上書きしない。
func renumber(root string, plan []renumbering) error {
	if len(plan) == 0 {
		return nil
	}

	tree, err := os.OpenRoot(root)
	if err != nil {
		return xerrors.Wrap(err, "ルートを開けません")
	}

	defer func() { _ = tree.Close() }()

	for _, item := range plan {
		if err := tree.Rename(filepath.FromSlash(item.From), filepath.FromSlash(item.To)); err != nil {
			return xerrors.Wrap(err, item.From+" の番号を変えられません")
		}
	}

	return nil
}
