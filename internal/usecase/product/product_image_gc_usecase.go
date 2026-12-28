//go:generate mockgen -source=$GOFILE -destination=mock/mock_$GOFILE.gen.go -package=mock_$GOPACKAGE

package product

import (
	"context"
	"slices"
	"strings"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/observability"
	"go-boilerplate/internal/usecase/boundary/clock"
	"go-boilerplate/internal/usecase/boundary/objectstorage"
	"go-boilerplate/internal/usecase/product/query"
	"go-boilerplate/pkg/xerrors"
)

const (
	// DefaultImageGCBatchSize は、1 バッチあたりのオブジェクト列挙件数の既定値です。
	DefaultImageGCBatchSize int32 = 1_000
	// DefaultImageGCGrace は、アップロードされた画像を未参照でも回収しない既定の猶予期間であり、指定できる下限です。
	// 猶予が要る理由は docs/spec/usecase/product.md の SweepOrphans notes を参照。
	DefaultImageGCGrace = 24 * time.Hour
)

var (
	errImageListingStalled = xerrors.Wrap(apperror.ErrUnavailable, "product image listing did not advance")
	errImageListingUndated = xerrors.Wrap(apperror.ErrUnavailable, "product image listing has an object without modification time")
)

// ImageGCResult は、未参照画像の回収結果です。
type ImageGCResult struct {
	// Deleted は、削除したオブジェクト件数です。dryRun の場合は削除対象となった件数です。
	Deleted int64
	// Scanned は、猶予期間を過ぎており参照の有無を照合したオブジェクト件数です。
	Scanned int64
}

// ImageGCUsecase は、どの商品からも参照されていない画像オブジェクトを回収するユースケースを定義します。
type ImageGCUsecase interface {
	// SweepOrphans は、更新時刻と、キーの UUIDv7 が持つ時刻の両方から grace より長く経過し、どの商品からも
	// 参照されていない商品画像オブジェクトを batchSize 件ずつ削除し、結果を返します。アップロードが採番する形でないキーは更新時刻だけで決めます。
	// dryRun が true の場合は削除を行わず、Deleted に削除対象の件数を返します。
	// grace / batchSize が 0 以下の場合は、それぞれ既定値を用います。正の grace が DefaultImageGCGrace より短い場合は
	// apperror.ErrInvalidArgument を返します。
	// 一覧に更新時刻の分からない画像があるか、続きの有無か位置がはっきりしないか、位置が使用済みの場合は、
	// そのページを 1 件も削除せず apperror.ErrUnavailable を返します。
	// エラーを返す場合も、失敗したページより前に削除済みの累計を結果に含めます
	// （理由は docs/spec/usecase/product.md の SweepOrphans errors）。
	SweepOrphans(ctx context.Context, grace time.Duration, batchSize int32, dryRun bool) (ImageGCResult, error)
}

type imageGCUsecase struct {
	tracer  observability.LayerTracer
	clock   clock.Clock
	storage objectstorage.Storage
	images  query.ProductImageQueryService
}

// imageGCPageResult は、1 ページ分の回収結果です。
type imageGCPageResult struct {
	// scanned は、このページで参照の有無を照合したオブジェクト件数です。
	scanned int64
	// deleted は、このページで削除したオブジェクト件数です。dryRun の場合は削除対象となった件数です。
	deleted int64
	// nextCursor は、次ページの列挙境界です。空なら最終ページです。
	nextCursor string
}

// NewImageGC は、ImageGCUsecase を初期化します。
func NewImageGC(
	tf observability.TracerFactory,
	clk clock.Clock,
	storage objectstorage.Storage,
	images query.ProductImageQueryService,
) ImageGCUsecase {
	return &imageGCUsecase{
		tracer:  tf.Usecase(),
		clock:   clk,
		storage: storage,
		images:  images,
	}
}

func (u *imageGCUsecase) SweepOrphans(
	ctx context.Context, grace time.Duration, batchSize int32, dryRun bool,
) (ImageGCResult, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if grace <= 0 {
		grace = DefaultImageGCGrace
	}
	if grace < DefaultImageGCGrace {
		return ImageGCResult{}, xerrors.Wrap(apperror.ErrInvalidArgument, "grace must not be shorter than "+DefaultImageGCGrace.String())
	}
	if batchSize <= 0 {
		batchSize = DefaultImageGCBatchSize
	}
	cutoff := u.clock.Now().Add(-grace)

	var (
		result ImageGCResult
		cursor string
	)
	used := make(map[string]struct{})
	for {
		page, err := u.sweepPage(ctx, cutoff, cursor, used, batchSize, dryRun)
		if err != nil {
			return result, err
		}
		result.Deleted += page.deleted
		result.Scanned += page.scanned

		if page.nextCursor == "" {
			return result, nil
		}
		used[page.nextCursor] = struct{}{}
		cursor = page.nextCursor
	}
}

// sweepPage は、1 ページ分の列挙・参照照合・削除を実行します。更新時刻がゼロ値のオブジェクトがあれば
// errImageListingUndated を、次の位置が used にあれば errImageListingStalled を、照合も削除もせずに返します。
func (u *imageGCUsecase) sweepPage(
	ctx context.Context, cutoff time.Time, cursor string, used map[string]struct{}, batchSize int32, dryRun bool,
) (imageGCPageResult, error) {
	listed, err := u.storage.List(ctx, objectstorage.ListQuery{
		Prefix: imageKeyPrefix,
		Cursor: cursor,
		Limit:  batchSize,
	})
	if err != nil {
		return imageGCPageResult{}, err
	}

	if slices.ContainsFunc(listed.Objects, func(o objectstorage.Object) bool { return o.ModifiedAt.IsZero() }) {
		return imageGCPageResult{}, errImageListingUndated
	}
	if _, repeated := used[listed.NextCursor]; repeated {
		return imageGCPageResult{}, errImageListingStalled
	}

	page := imageGCPageResult{nextCursor: listed.NextCursor}
	candidates := agedImageKeys(listed.Objects, cutoff)
	if len(candidates) == 0 {
		return page, nil
	}
	page.scanned = int64(len(candidates))

	// 参照照合の失敗はそのまま伝播し、このページの削除は行わない（fail-open 禁止。理由は
	// docs/spec/usecase/product.md の SweepOrphans notes）。
	referenced, err := u.images.FilterExistingImagePaths(ctx, candidates)
	if err != nil {
		return imageGCPageResult{}, err
	}

	orphans := excludeKeys(candidates, referenced)
	if len(orphans) == 0 {
		return page, nil
	}
	if dryRun {
		page.deleted = int64(len(orphans))
		return page, nil
	}

	if err := u.storage.Delete(ctx, orphans); err != nil {
		return imageGCPageResult{}, err
	}
	page.deleted = int64(len(orphans))
	return page, nil
}

// agedImageKeys は、猶予期間を過ぎた商品画像オブジェクトのキーを返します。接頭辞を再検査する理由は
// docs/spec/usecase/product.md の SweepOrphans notes を参照。
func agedImageKeys(objects []objectstorage.Object, cutoff time.Time) []string {
	keys := make([]string, 0, len(objects))
	for _, o := range objects {
		if !strings.HasPrefix(o.Key, imageKeyPrefix) {
			continue
		}
		if !o.ModifiedAt.Before(cutoff) {
			continue
		}
		if issuedAt, ok := imageKeyTime(o.Key); ok && !issuedAt.Before(cutoff) {
			continue
		}
		keys = append(keys, o.Key)
	}
	return keys
}

// excludeKeys は、keys から excluded に含まれるものを取り除いた並びを返します。
func excludeKeys(keys, excluded []string) []string {
	if len(excluded) == 0 {
		return keys
	}
	excludedSet := make(map[string]struct{}, len(excluded))
	for _, k := range excluded {
		excludedSet[k] = struct{}{}
	}
	remained := make([]string, 0, len(keys))
	for _, k := range keys {
		if _, ok := excludedSet[k]; !ok {
			remained = append(remained, k)
		}
	}
	return remained
}
