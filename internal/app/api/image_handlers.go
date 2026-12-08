package api

import (
	"errors"
	"net/http"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/images"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/go-chi/chi/v5"
)

type imageHandlers struct{ service images.Application }

func (h imageHandlers) create(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := imageRequestIdentity(w, r)
	if !ok {
		return
	}
	var input images.CreateInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_image", "Image name, slug and description are required")
		return
	}
	image, err := h.service.Create(r.Context(), user, organizationID, input)
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, image)
}

func (h imageHandlers) list(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := imageRequestIdentity(w, r)
	if !ok {
		return
	}
	items, err := h.service.List(r.Context(), user, organizationID)
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h imageHandlers) get(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := imageRequestIdentity(w, r)
	if !ok {
		return
	}
	imageID := chi.URLParam(r, "imageID")
	if !tenancy.IsUUID(imageID) {
		writeError(w, http.StatusBadRequest, "invalid_image_id", "image_id must be a UUID")
		return
	}
	image, err := h.service.Get(r.Context(), user, organizationID, imageID)
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, image)
}

func (h imageHandlers) registerVersion(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := imageRequestIdentity(w, r)
	if !ok {
		return
	}
	imageID := chi.URLParam(r, "imageID")
	if !tenancy.IsUUID(imageID) {
		writeError(w, http.StatusBadRequest, "invalid_image_id", "image_id must be a UUID")
		return
	}
	var input images.RegisterVersionInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_image_version", "Image version metadata is invalid")
		return
	}
	version, err := h.service.RegisterVersion(r.Context(), user, organizationID, imageID, input)
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, version)
}

func (h imageHandlers) publishVersion(w http.ResponseWriter, r *http.Request) {
	h.changeVersionStatus(w, r, true)
}

func (h imageHandlers) deprecateVersion(w http.ResponseWriter, r *http.Request) {
	h.changeVersionStatus(w, r, false)
}

func (h imageHandlers) changeVersionStatus(w http.ResponseWriter, r *http.Request, publish bool) {
	user, organizationID, ok := imageRequestIdentity(w, r)
	if !ok {
		return
	}
	imageID, versionID := chi.URLParam(r, "imageID"), chi.URLParam(r, "versionID")
	if !tenancy.IsUUID(imageID) || !tenancy.IsUUID(versionID) {
		writeError(w, http.StatusBadRequest, "invalid_image_version_id", "image_id and version_id must be UUIDs")
		return
	}
	var (
		version images.Version
		err     error
	)
	if publish {
		version, err = h.service.PublishVersion(r.Context(), user, organizationID, imageID, versionID)
	} else {
		version, err = h.service.DeprecateVersion(r.Context(), user, organizationID, imageID, versionID)
	}
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, version)
}

func imageRequestIdentity(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return "", "", false
	}
	organizationID := chi.URLParam(r, "organizationID")
	if !tenancy.IsUUID(organizationID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return "", "", false
	}
	return user.ID, organizationID, true
}

func writeImageError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, images.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_image_request", "The image metadata, digest or version is invalid")
	case errors.Is(err, images.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to manage or read organization images")
	case errors.Is(err, images.ErrNotFound):
		writeError(w, http.StatusNotFound, "image_not_found", "The image or version was not found in this organization")
	case errors.Is(err, images.ErrConflict):
		writeError(w, http.StatusConflict, "image_conflict", "The image slug, version or requested state conflicts with an existing record")
	case errors.Is(err, images.ErrBlobNotFound):
		writeError(w, http.StatusConflict, "image_blob_missing", "Import the QCOW2 file into the configured image store before registering or publishing this version")
	case errors.Is(err, images.ErrDigestMismatch):
		writeError(w, http.StatusUnprocessableEntity, "image_digest_mismatch", "The stored image bytes do not match the registered SHA-256 digest or size")
	default:
		writeError(w, http.StatusInternalServerError, "image_catalogue_unavailable", "The organization image catalogue could not complete the request")
	}
}
