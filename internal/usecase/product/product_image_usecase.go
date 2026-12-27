package product

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"go-boilerplate/internal/apperror"
	"go-boilerplate/internal/domain/product"
	"go-boilerplate/internal/usecase/boundary/auth"
	"go-boilerplate/internal/usecase/boundary/authz"
	"go-boilerplate/internal/usecase/boundary/objectstorage"
	"go-boilerplate/pkg/uuid"
	"go-boilerplate/pkg/xerrors"
)

// imageKeyPrefix は、商品画像オブジェクトキーの接頭辞です。
const imageKeyPrefix = "products/"

// imageCacheControl は、商品画像の配信時に返す Cache-Control です。
// 画像の差し替えは既存キーを上書きせず別の UUID を採番するため、同一キーの内容は不変です。
const imageCacheControl = "public, max-age=31536000, immutable"

const imageReferenceMargin = time.Hour

// imageReferenceWindow は、アップロードした画像を商品から新しく参照できる期間です。
// 理由は docs/spec/usecase/product.md の SweepOrphans notes を参照。
const imageReferenceWindow = DefaultImageGCGrace - imageReferenceMargin

// allowedImageContentTypes は、許可する画像 Content-Type から拡張子への対応表です。
var allowedImageContentTypes = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/webp": "webp",
}

// imageExtensions は、アップロードが画像のキーに付ける拡張子です。
var imageExtensions = slices.Collect(maps.Values(allowedImageContentTypes))

// UploadProductImageParams は、商品画像アップロードの入力です。
type UploadProductImageParams struct {
	// ContentType は、実バイトから判定した画像の MIME タイプです。
	ContentType string
	// Data は、画像のバイト列です。
	Data []byte
}

// ProductImageView は、商品画像アップロード結果の出力 DTO です。
type ProductImageView struct {
	// Path は、格納されたオブジェクトのパス（キー）です。表示 URL は上位が組み立てます。
	Path string
}

func (u *usecase) UploadProductImage(ctx context.Context, authn *auth.Authn, params UploadProductImageParams) (ProductImageView, error) {
	ctx, endSpan := u.tracer.Start(ctx)
	defer endSpan()

	if authn == nil {
		return ProductImageView{}, apperror.ErrUnauthenticated
	}
	if err := u.authorizer.Authorize(ctx, authn, authz.ActionProductImageUpload, authz.NewResource("product", nil)); err != nil {
		return ProductImageView{}, err
	}

	if len(params.Data) == 0 {
		return ProductImageView{}, xerrors.Wrap(apperror.ErrValidation, "image must not be empty")
	}
	ext, ok := allowedImageContentTypes[params.ContentType]
	if !ok {
		return ProductImageView{}, xerrors.Wrap(apperror.ErrUnsupportedMediaType, "unsupported image content type: "+params.ContentType)
	}
	if int64(len(params.Data)) > u.maxUploadBytes {
		return ProductImageView{}, xerrors.Wrap(apperror.ErrPayloadTooLarge, "image exceeds the maximum upload size")
	}

	id, err := uuid.New()
	if err != nil {
		return ProductImageView{}, xerrors.Wrap(err, "failed to generate object key")
	}
	key := imageKeyPrefix + id.String() + "." + ext

	path, err := u.storage.Put(ctx, objectstorage.PutObject{
		Key:          key,
		Body:         params.Data,
		ContentType:  params.ContentType,
		CacheControl: imageCacheControl,
	})
	if err != nil {
		return ProductImageView{}, err
	}

	return ProductImageView{Path: string(path)}, nil
}

// ensureImagesReferenceable は、images のうち current に無いパスが、now の時点で新しく参照できることを検証します。
func ensureImagesReferenceable(images, current []product.Image, now time.Time) error {
	for _, img := range images {
		if slices.ContainsFunc(current, func(c product.Image) bool { return c.ImagePath() == img.ImagePath() }) {
			continue
		}
		issuedAt, ok := imageKeyTime(img.ImagePath())
		if !ok || issuedAt.Before(now.Add(-imageReferenceWindow)) {
			return apperror.WithDetails(
				xerrors.Wrap(apperror.ErrValidation, "image path is expired or not issued by the upload"),
				product.FieldImages,
			)
		}
	}
	return nil
}

// imageKeyTime は、アップロードが採番する形（products/{UUIDv7}.{拡張子}）のキーが持つ時刻を返します。
func imageKeyTime(key string) (time.Time, bool) {
	file, hasPrefix := strings.CutPrefix(key, imageKeyPrefix)
	name, ext, _ := strings.Cut(file, ".")
	if !hasPrefix || !slices.Contains(imageExtensions, ext) {
		return time.Time{}, false
	}
	id, err := uuid.Parse(name)
	if err != nil || id.String() != name {
		return time.Time{}, false
	}
	return id.Time()
}
