package images

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresRepository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *PostgresRepository { return &PostgresRepository{db: db} }

func (r *PostgresRepository) Create(ctx context.Context, userID, organizationID string, input CreateInput) (Image, error) {
	if r == nil || r.db == nil {
		return Image{}, ErrNotConfigured
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Image{}, fmt.Errorf("begin image create transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	image, err := scanImage(tx.QueryRow(ctx, `
INSERT INTO images.catalog(organization_id,name,slug,description,created_by_user_id)
VALUES($1::uuid,$2,$3,$4,$5::uuid)
RETURNING id::text,organization_id::text,name,slug,description,created_by_user_id::text,created_at,updated_at`,
		organizationID, input.Name, input.Slug, input.Description, userID))
	if err != nil {
		return Image{}, translateError(err)
	}
	if err := appendAudit(ctx, tx, organizationID, userID, "image.created", map[string]any{"image_id": image.ID, "slug": image.Slug}); err != nil {
		return Image{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Image{}, fmt.Errorf("commit image create transaction: %w", err)
	}
	return image, nil
}

func (r *PostgresRepository) List(ctx context.Context, userID, organizationID string) ([]Image, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return nil, fmt.Errorf("begin image list transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `
SELECT id::text,organization_id::text,name,slug,description,created_by_user_id::text,created_at,updated_at
FROM images.catalog
WHERE organization_id=$1::uuid
ORDER BY name,id`, organizationID)
	if err != nil {
		return nil, translateError(err)
	}
	items := make([]Image, 0)
	for rows.Next() {
		item, scanErr := scanImage(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		items = append(items, item)
		if len(items) > 500 {
			rows.Close()
			return nil, ErrConflict
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit image list transaction: %w", err)
	}
	return items, nil
}

func (r *PostgresRepository) Get(ctx context.Context, userID, organizationID, imageID string) (Image, error) {
	if r == nil || r.db == nil {
		return Image{}, ErrNotConfigured
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Image{}, fmt.Errorf("begin image detail transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	image, err := scanImage(tx.QueryRow(ctx, `
SELECT id::text,organization_id::text,name,slug,description,created_by_user_id::text,created_at,updated_at
FROM images.catalog WHERE organization_id=$1::uuid AND id=$2::uuid`, organizationID, imageID))
	if err != nil {
		return Image{}, translateError(err)
	}
	rows, err := tx.Query(ctx, versionSelect+` WHERE organization_id=$1::uuid AND image_id=$2::uuid ORDER BY created_at DESC,id`, organizationID, imageID)
	if err != nil {
		return Image{}, translateError(err)
	}
	image.Versions = make([]Version, 0)
	for rows.Next() {
		version, scanErr := scanVersion(rows)
		if scanErr != nil {
			rows.Close()
			return Image{}, scanErr
		}
		image.Versions = append(image.Versions, version)
		if len(image.Versions) > 200 {
			rows.Close()
			return Image{}, ErrConflict
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Image{}, err
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return Image{}, fmt.Errorf("commit image detail transaction: %w", err)
	}
	return image, nil
}

func (r *PostgresRepository) RegisterVersion(ctx context.Context, userID, organizationID, imageID string, input RegisterVersionInput) (Version, error) {
	if r == nil || r.db == nil {
		return Version{}, ErrNotConfigured
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Version{}, fmt.Errorf("begin image version transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	version, err := scanVersion(tx.QueryRow(ctx, `
INSERT INTO images.versions(
  organization_id,image_id,version,format,architecture,minimum_disk_gib,size_bytes,sha256_digest,created_by_user_id
)
SELECT $1::uuid,c.id,$3,$4,$5,$6,$7,$8,$9::uuid
FROM images.catalog c
WHERE c.organization_id=$1::uuid AND c.id=$2::uuid
RETURNING id::text,image_id::text,organization_id::text,version,format,architecture,minimum_disk_gib,size_bytes,sha256_digest,status,created_by_user_id::text,created_at,published_at,deprecated_at`,
		organizationID, imageID, input.Version, input.Format, input.Architecture, input.MinimumDiskGiB, input.SizeBytes, input.SHA256Digest, userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Version{}, ErrNotFound
		}
		return Version{}, translateError(err)
	}
	if err := appendAudit(ctx, tx, organizationID, userID, "image.version.registered", map[string]any{
		"image_id": imageID, "version_id": version.ID, "version": version.Version, "sha256_digest": version.SHA256Digest,
	}); err != nil {
		return Version{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Version{}, fmt.Errorf("commit image version transaction: %w", err)
	}
	return version, nil
}

func (r *PostgresRepository) GetVersion(ctx context.Context, userID, organizationID, imageID, versionID string) (Version, error) {
	if r == nil || r.db == nil {
		return Version{}, ErrNotConfigured
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Version{}, fmt.Errorf("begin image version lookup: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	version, err := scanVersion(tx.QueryRow(ctx, versionSelect+` WHERE organization_id=$1::uuid AND image_id=$2::uuid AND id=$3::uuid`, organizationID, imageID, versionID))
	if err != nil {
		return Version{}, translateError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Version{}, err
	}
	return version, nil
}

func (r *PostgresRepository) ChangeVersionStatus(ctx context.Context, userID, organizationID, imageID, versionID, status string) (Version, error) {
	if r == nil || r.db == nil {
		return Version{}, ErrNotConfigured
	}
	if status != VersionPublished && status != VersionDeprecated {
		return Version{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Version{}, fmt.Errorf("begin image version status transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	query := `UPDATE images.versions SET status=$4,
 published_at=CASE WHEN $4='published' THEN statement_timestamp() ELSE published_at END,
 deprecated_at=CASE WHEN $4='deprecated' THEN statement_timestamp() ELSE deprecated_at END
WHERE organization_id=$1::uuid AND image_id=$2::uuid AND id=$3::uuid AND status=$5
RETURNING id::text,image_id::text,organization_id::text,version,format,architecture,minimum_disk_gib,size_bytes,sha256_digest,status,created_by_user_id::text,created_at,published_at,deprecated_at`
	fromStatus := VersionDraft
	action := "image.version.published"
	if status == VersionDeprecated {
		fromStatus = VersionPublished
		action = "image.version.deprecated"
	}
	version, err := scanVersion(tx.QueryRow(ctx, query, organizationID, imageID, versionID, status, fromStatus))
	if err != nil {
		return Version{}, translateError(err)
	}
	if err := appendAudit(ctx, tx, organizationID, userID, action, map[string]any{
		"image_id": imageID, "version_id": version.ID, "version": version.Version, "sha256_digest": version.SHA256Digest,
	}); err != nil {
		return Version{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Version{}, fmt.Errorf("commit image version status transaction: %w", err)
	}
	return version, nil
}

const versionSelect = `
SELECT id::text,image_id::text,organization_id::text,version,format,architecture,
       minimum_disk_gib,size_bytes,sha256_digest,status,created_by_user_id::text,
       created_at,published_at,deprecated_at
FROM images.versions`

type rowScanner interface{ Scan(...any) error }

func scanImage(row rowScanner) (Image, error) {
	var image Image
	err := row.Scan(&image.ID, &image.OrganizationID, &image.Name, &image.Slug, &image.Description,
		&image.CreatedByUserID, &image.CreatedAt, &image.UpdatedAt)
	return image, translateError(err)
}

func scanVersion(row rowScanner) (Version, error) {
	var version Version
	err := row.Scan(&version.ID, &version.ImageID, &version.OrganizationID, &version.Version, &version.Format,
		&version.Architecture, &version.MinimumDiskGiB, &version.SizeBytes, &version.SHA256Digest,
		&version.Status, &version.CreatedByUserID, &version.CreatedAt, &version.PublishedAt, &version.DeprecatedAt)
	return version, translateError(err)
}

func appendAudit(ctx context.Context, tx pgx.Tx, organizationID, actorUserID, action string, metadata map[string]any) error {
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("encode image audit metadata: %w", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit.events(organization_id,actor_user_id,target_user_id,action,metadata)
VALUES($1::uuid,$2::uuid,NULL,$3,$4::jsonb)`, organizationID, actorUserID, action, encoded)
	if err != nil {
		return translateError(fmt.Errorf("append image audit event: %w", err))
	}
	return nil
}

func translateError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "42501":
			return ErrForbidden
		case "23505", "23503":
			return ErrConflict
		case "P0002":
			return ErrNotFound
		case "P0001":
			return ErrConflict
		case "22023":
			return ErrInvalidInput
		}
	}
	return err
}

var _ Repository = (*PostgresRepository)(nil)
