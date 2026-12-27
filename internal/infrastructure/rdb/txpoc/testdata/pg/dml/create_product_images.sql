-- CreateProductImagesIfAbsent
INSERT INTO
    product_images (
        id,
        product_id,
        image_path,
        display_sort
    )
SELECT
    src.id,
    $1,
    src.image_path,
    src.display_sort
FROM (
    SELECT
        UNNEST($2::UUID[]) AS id,
        UNNEST($3::TEXT[]) AS image_path,
        UNNEST($4::SMALLINT[]) AS display_sort
) AS src
ON CONFLICT ON CONSTRAINT product_images_id_primary DO NOTHING;
