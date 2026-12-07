// Package handler provides HTTP handlers
// Public user profile and avatar handler per AI.md PART 34
package handler

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
	"golang.org/x/image/bmp"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	_ "image/gif"
	_ "image/jpeg"

	"github.com/go-chi/chi/v5"
)

// Avatar validation failures are sentinel errors so HTTP callers can map them
// to a 400 and to a translation key. Comparing err.Error() text instead would
// silently degrade to a 500 the moment the wording changes, and would put an
// untranslated English string in the response body.
var (
	// ErrAvatarInvalidType is returned when the avatar type is not gravatar or upload.
	ErrAvatarInvalidType = errors.New("avatar type must be gravatar or upload")
	// ErrAvatarNoFile is returned when an upload carries no file.
	ErrAvatarNoFile = errors.New("no file uploaded")
	// ErrAvatarTooLarge is returned when an uploaded avatar exceeds 2 MB.
	ErrAvatarTooLarge = errors.New("file too large (max 2MB)")
	// ErrAvatarInvalidImage is returned when an uploaded avatar is not an allowed raster image.
	ErrAvatarInvalidImage = errors.New("invalid image type")
)

// avatarErrorKeys maps each avatar validation sentinel to its translation key.
var avatarErrorKeys = map[error]string{
	ErrAvatarInvalidType:  "errors.user.public.avatar_invalid_type",
	ErrAvatarNoFile:       "errors.user.public.no_file_uploaded",
	ErrAvatarTooLarge:     "errors.user.public.avatar_file_too_large",
	ErrAvatarInvalidImage: "errors.user.public.avatar_invalid_image_type",
}

// avatarValidationKey returns the translation key for an avatar validation
// failure, and false when err is not a validation failure at all.
func avatarValidationKey(err error) (string, bool) {
	for sentinel, key := range avatarErrorKeys {
		if errors.Is(err, sentinel) {
			return key, true
		}
	}
	return "", false
}

// UserPublicHandler handles public user profiles and avatars
type UserPublicHandler struct {
	DB        *database.Store
	avatarDir string
}

// NewUserPublicHandler creates a new UserPublicHandler
func NewUserPublicHandler(db *database.Store) *UserPublicHandler {
	return &UserPublicHandler{DB: db}
}

// PublicUserProfile represents a public user profile response
// Per AI.md PART 34: Only public fields returned
type PublicUserProfile struct {
	Username    string     `json:"username"`
	Email       string     `json:"email,omitempty"`
	DisplayName string     `json:"display_name,omitempty"`
	Avatar      AvatarInfo `json:"avatar"`
	Bio         string     `json:"bio,omitempty"`
	Location    string     `json:"location,omitempty"`
	Website     string     `json:"website,omitempty"`
	Verified    bool       `json:"verified"`
	CreatedAt   time.Time  `json:"created_at"`
}

// AvatarInfo represents avatar URLs in different sizes
type AvatarInfo struct {
	Type string            `json:"type"`
	URLs map[string]string `json:"urls"`
}

// LoadPublicUserProfile returns the same public profile payload used by GET /api/v1/public/users/:username.
func LoadPublicUserProfile(db *database.Store, username string, viewerUserID int64) (*PublicUserProfile, error) {
	h := NewUserPublicHandler(db)
	return h.loadPublicProfile(username, viewerUserID)
}

func (h *UserPublicHandler) loadPublicProfile(username string, viewerUserID int64) (*PublicUserProfile, error) {
	username = strings.ToLower(strings.TrimSpace(username))

	var user struct {
		ID            int64
		Username      string
		DisplayName   sql.NullString
		Email         string
		Bio           sql.NullString
		Location      sql.NullString
		Website       sql.NullString
		Visibility    string
		ShowEmail     bool
		AvatarType    sql.NullString
		AvatarURL     sql.NullString
		EmailVerified bool
		CreatedAt     time.Time
	}

	// created_at is scanned as an untyped value and parsed in Go. Legacy rows
	// written before timestamps were canonicalized hold a Go time.Time.String()
	// layout the driver cannot scan into a time.Time, which would fail the whole
	// profile lookup rather than just losing the join date.
	var createdAtRaw interface{}

	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT id, username, display_name, email, bio, location, website, visibility,
		       COALESCE((SELECT show_email FROM user_preferences WHERE user_id = users.id), 0),
		       avatar_type, avatar_url, email_verified, created_at
		FROM users
		WHERE LOWER(username) = ? AND is_active = 1 AND is_banned = 0
	`, username).Scan(
		&user.ID, &user.Username, &user.DisplayName, &user.Email,
		&user.Bio, &user.Location, &user.Website, &user.Visibility,
		&user.ShowEmail,
		&user.AvatarType, &user.AvatarURL, &user.EmailVerified, &createdAtRaw,
	)
	if err != nil {
		return nil, err
	}

	if parsed, ok := dbtime.ParseStoredTimestamp(createdAtRaw); ok {
		user.CreatedAt = parsed
	}

	if user.Visibility == "private" && viewerUserID != user.ID {
		return nil, sql.ErrNoRows
	}

	return &PublicUserProfile{
		Username:    user.Username,
		Email:       publicProfileEmail(user.Email, user.ShowEmail, user.Visibility),
		DisplayName: user.DisplayName.String,
		Avatar:      buildAvatarInfo(user.Email, user.AvatarType, user.AvatarURL),
		Bio:         user.Bio.String,
		Location:    user.Location.String,
		Website:     user.Website.String,
		Verified:    user.EmailVerified,
		CreatedAt:   user.CreatedAt,
	}, nil
}

func publicProfileEmail(email string, showEmail bool, visibility string) string {
	if !showEmail || visibility != "public" {
		return ""
	}
	return email
}

// GetPublicProfile returns a public user profile
// Route: GET /api/v1/public/users/:username
// Per AI.md PART 34: Private profiles return 404 (not 403) to prevent existence leakage
// @Summary Get public profile
// @Description Get the public profile of a user by username.
// @Tags User
// @Produce json
// @Param username path string true "Username"
// @Success 200 {object} map[string]interface{} "Public user profile"
// @Failure 404 {object} map[string]interface{} "User not found or profile is private"
// @Router /api/v1/public/users/{username} [get]
func (h *UserPublicHandler) GetPublicProfile(w http.ResponseWriter, r *http.Request) {
	username := strings.ToLower(chi.URLParam(r, "username"))
	var viewerUserID int64
	if currentUser, ok := middleware.GetCurrentUser(r); ok {
		viewerUserID = currentUser.ID
	}

	profile, err := h.loadPublicProfile(username, viewerUserID)
	if err == sql.ErrNoRows {
		NotFound(w, r, Translate(r, "errors.user.public.user_not_found"))
		return
	}
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.database_error"))
		return
	}

	writeJSON(w, http.StatusOK, profile)
}

// GetGravatarURL generates a Gravatar URL for an email address
// Per AI.md PART 34: Uses MD5 hash of lowercase trimmed email
func GetGravatarURL(email string, size int) string {
	email = strings.TrimSpace(strings.ToLower(email))
	hash := md5.Sum([]byte(email))
	return fmt.Sprintf("https://www.gravatar.com/avatar/%x?s=%d&d=identicon", hash, size)
}

func buildAvatarInfo(email string, avatarType sql.NullString, avatarURL sql.NullString) AvatarInfo {
	aType := "gravatar"
	if avatarType.Valid && avatarType.String != "" {
		aType = avatarType.String
	}
	if aType == "url" {
		aType = "gravatar"
	}

	urls := make(map[string]string)
	switch aType {
	case "gravatar":
		urls["256"] = GetGravatarURL(email, 256)
		urls["128"] = GetGravatarURL(email, 128)
		urls["64"] = GetGravatarURL(email, 64)
		urls["32"] = GetGravatarURL(email, 32)
	case "upload":
		if avatarURL.Valid {
			base := avatarURL.String
			urls["original"] = base
			if strings.HasSuffix(base, "_original.png") {
				for _, size := range []string{"256", "128", "64", "32"} {
					urls[size] = strings.TrimSuffix(base, "_original.png") + "_" + size + ".png"
				}
			} else {
				urls["256"], urls["128"], urls["64"], urls["32"] = base, base, base, base
			}
		}
	}

	return AvatarInfo{
		Type: aType,
		URLs: urls,
	}
}

// AvatarResponse represents the response for avatar endpoints
type AvatarResponse struct {
	Type string            `json:"type"`
	URLs map[string]string `json:"urls"`
}

// AvatarUploadRequest represents avatar upload metadata shared by REST and GraphQL.
type AvatarUploadRequest struct {
	Filename    string
	Size        int64
	ContentType string
	File        io.Reader
}

// LoadCurrentUserAvatar returns the same avatar payload used by GET /api/v1/users/avatar.
func LoadCurrentUserAvatar(db *database.Store, userID int64) (*AvatarResponse, error) {
	h := NewUserPublicHandler(db)
	return h.loadCurrentUserAvatar(userID)
}

// UpdateCurrentUserAvatar applies the same avatar update used by PATCH /api/v1/users/avatar.
func UpdateCurrentUserAvatar(db *database.Store, userID int64, req *UpdateAvatarRequest) (*AvatarResponse, error) {
	h := NewUserPublicHandler(db)
	if err := h.updateCurrentUserAvatar(userID, req); err != nil {
		return nil, err
	}
	return h.loadCurrentUserAvatar(userID)
}

// ResetCurrentUserAvatar applies the same avatar reset used by DELETE /api/v1/users/avatar.
func ResetCurrentUserAvatar(db *database.Store, userID int64) error {
	h := NewUserPublicHandler(db)
	return h.resetCurrentUserAvatar(userID)
}

// UploadCurrentUserAvatar applies the same avatar upload used by POST /api/v1/users/avatar.
func UploadCurrentUserAvatar(db *database.Store, userID int64, upload *AvatarUploadRequest) (*AvatarResponse, error) {
	h := NewUserPublicHandler(db)
	if err := h.uploadCurrentUserAvatar(userID, upload); err != nil {
		return nil, err
	}
	return h.loadCurrentUserAvatar(userID)
}

func (h *UserPublicHandler) loadCurrentUserAvatar(userID int64) (*AvatarResponse, error) {
	var avatarType, avatarURL sql.NullString
	var email string

	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT email, avatar_type, avatar_url
		FROM users WHERE id = ?
	`, userID).Scan(&email, &avatarType, &avatarURL)
	if err != nil {
		return nil, err
	}

	avatar := buildAvatarInfo(email, avatarType, avatarURL)
	return &AvatarResponse{
		Type: avatar.Type,
		URLs: avatar.URLs,
	}, nil
}

func (h *UserPublicHandler) updateCurrentUserAvatar(userID int64, req *UpdateAvatarRequest) error {
	if req == nil {
		return fmt.Errorf("invalid request")
	}

	if userID <= 0 || req.Type != "gravatar" && req.Type != "upload" {
		return ErrAvatarInvalidType
	}
	var avatarURL sql.NullString
	if req.Type == "upload" {
		expectedURL := fmt.Sprintf("/uploads/avatars/user_%d_original.png", userID)
		var stored sql.NullString
		if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
			`SELECT avatar_url FROM users WHERE id=? AND avatar_type='upload'`, userID).Scan(&stored); err != nil || !stored.Valid || stored.String != expectedURL {
			return ErrAvatarNoFile
		}
		if _, err := readUserAvatarOriginal(h.avatarStorageDirectory(), userID); err != nil {
			return ErrAvatarNoFile
		}
		avatarURL = stored
	}

	// updated_at is bound as canonical UTC text. Binding a raw time.Time makes
	// the SQLite driver serialize it as time.Time.String() in the host's LOCAL
	// zone, which no reader can compare against a UTC instant without guessing
	// the writer's offset.
	_, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE users
		SET avatar_type = ?, avatar_url = ?, updated_at = ?
		WHERE id = ?
	`, req.Type, avatarURL, dbtime.FormatSQLTimestamp(time.Now()), userID)
	if err != nil {
		return err
	}
	if req.Type == "gravatar" {
		return removeUserAvatarAssets(h.avatarStorageDirectory(), userID)
	}
	return nil
}

func (h *UserPublicHandler) resetCurrentUserAvatar(userID int64) error {
	// updated_at is bound as canonical UTC text rather than as a raw time.Time,
	// which the SQLite driver would serialize in the host's LOCAL zone.
	_, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE users
		SET avatar_type = 'gravatar', avatar_url = NULL, updated_at = ?
		WHERE id = ?
	`, dbtime.FormatSQLTimestamp(time.Now()), userID)
	if err != nil {
		return err
	}
	return removeUserAvatarAssets(h.avatarStorageDirectory(), userID)
}

func (h *UserPublicHandler) uploadCurrentUserAvatar(userID int64, upload *AvatarUploadRequest) error {
	if upload == nil || upload.File == nil || userID <= 0 {
		return ErrAvatarNoFile
	}
	if upload.Size > maxUserAvatarBytes {
		return ErrAvatarTooLarge
	}
	variants, err := makeUserAvatarVariants(upload.File)
	if err != nil {
		return err
	}
	if err := writeUserAvatarAssets(h.avatarStorageDirectory(), userID, variants); err != nil {
		return err
	}
	avatarURL := fmt.Sprintf("/uploads/avatars/user_%d_original.png", userID)
	result, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE users
		SET avatar_type = 'upload', avatar_url = ?, updated_at = ?
		WHERE id = ?
	`, avatarURL, dbtime.FormatSQLTimestamp(time.Now()), userID)
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return sql.ErrNoRows
	}
	return nil
}

const (
	maxUserAvatarBytes  = 2 * 1024 * 1024
	maxUserAvatarPixels = 20_000_000
)

func (h *UserPublicHandler) avatarStorageDirectory() string {
	if h.avatarDir != "" {
		return h.avatarDir
	}
	return filepath.Join(paths.GetDataDir(), "uploads", "avatars")
}

func makeUserAvatarVariants(reader io.Reader) (map[string][]byte, error) {
	if reader == nil {
		return nil, ErrAvatarNoFile
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxUserAvatarBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read avatar upload: %w", err)
	}
	if len(data) == 0 {
		return nil, ErrAvatarNoFile
	}
	if len(data) > maxUserAvatarBytes {
		return nil, ErrAvatarTooLarge
	}
	decoded, format, err := decodeUserAvatar(data)
	if err != nil || !allowedUserAvatarFormat(format) {
		return nil, ErrAvatarInvalidImage
	}
	configImage := decoded.Bounds()
	if configImage.Dx() < 64 || configImage.Dy() < 64 || int64(configImage.Dx())*int64(configImage.Dy()) > maxUserAvatarPixels {
		return nil, ErrAvatarInvalidImage
	}
	width, height := decoded.Bounds().Dx(), decoded.Bounds().Dy()
	side := min(width, height)
	left := decoded.Bounds().Min.X + (width-side)/2
	top := decoded.Bounds().Min.Y + (height-side)/2
	crop := image.Rect(left, top, left+side, top+side)
	square := image.NewNRGBA(image.Rect(0, 0, side, side))
	draw.Draw(square, square.Bounds(), decoded, crop.Min, draw.Src)
	if side > 1024 {
		square = resizeUserAvatar(square, 1024)
	}
	variants := make(map[string][]byte, 5)
	for _, variant := range []struct {
		name string
		size int
	}{{"original", square.Bounds().Dx()}, {"256", 256}, {"128", 128}, {"64", 64}, {"32", 32}} {
		resized := resizeUserAvatar(square, variant.size)
		var encoded bytes.Buffer
		if err := png.Encode(&encoded, resized); err != nil {
			return nil, fmt.Errorf("encode avatar image: %w", err)
		}
		variants[variant.name] = encoded.Bytes()
	}
	return variants, nil
}

func allowedUserAvatarFormat(format string) bool {
	switch format {
	case "png", "jpeg", "gif", "bmp", "webp", "ico":
		return true
	default:
		return false
	}
}

func decodeUserAvatar(data []byte) (image.Image, string, error) {
	if len(data) >= 6 && binary.LittleEndian.Uint16(data[0:2]) == 0 && binary.LittleEndian.Uint16(data[2:4]) == 1 {
		decoded, err := decodeICOAvatar(data)
		return decoded, "ico", err
	}
	decoded, format, err := image.Decode(bytes.NewReader(data))
	return decoded, format, err
}

func decodeICOAvatar(data []byte) (image.Image, error) {
	if len(data) < 22 {
		return nil, ErrAvatarInvalidImage
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count < 1 || count > 256 || len(data) < 6+count*16 {
		return nil, ErrAvatarInvalidImage
	}
	selectedOffset, selectedSize, selectedArea := 0, 0, -1
	for index := 0; index < count; index++ {
		entry := data[6+index*16 : 6+(index+1)*16]
		width, height := int(entry[0]), int(entry[1])
		if width == 0 {
			width = 256
		}
		if height == 0 {
			height = 256
		}
		size := int(binary.LittleEndian.Uint32(entry[8:12]))
		offset := int(binary.LittleEndian.Uint32(entry[12:16]))
		if offset < 6+count*16 || size <= 0 || offset > len(data) || size > len(data)-offset {
			continue
		}
		area := width * height
		if area > selectedArea {
			selectedOffset, selectedSize, selectedArea = offset, size, area
		}
	}
	if selectedArea < 0 {
		return nil, ErrAvatarInvalidImage
	}
	resource := data[selectedOffset : selectedOffset+selectedSize]
	if bytes.HasPrefix(resource, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return png.Decode(bytes.NewReader(resource))
	}
	if len(resource) < 40 {
		return nil, ErrAvatarInvalidImage
	}
	headerSize := int(binary.LittleEndian.Uint32(resource[:4]))
	width := int(int32(binary.LittleEndian.Uint32(resource[4:8])))
	dibHeight := int(int32(binary.LittleEndian.Uint32(resource[8:12])))
	bitsPerPixel := int(binary.LittleEndian.Uint16(resource[14:16]))
	compression := binary.LittleEndian.Uint32(resource[16:20])
	if headerSize < 40 || headerSize > len(resource) || width < 1 || width > 256 || dibHeight < 2 || dibHeight%2 != 0 || dibHeight > 512 || (bitsPerPixel != 1 && bitsPerPixel != 4 && bitsPerPixel != 8 && bitsPerPixel != 16 && bitsPerPixel != 24 && bitsPerPixel != 32) || (compression != 0 && compression != 3) {
		return nil, ErrAvatarInvalidImage
	}
	height := dibHeight / 2
	colorsUsed := int(binary.LittleEndian.Uint32(resource[32:36]))
	if colorsUsed == 0 && bitsPerPixel <= 8 {
		colorsUsed = 1 << bitsPerPixel
	}
	extraMasks := 0
	if headerSize == 40 && compression == 3 {
		extraMasks = 12
	}
	pixelOffset := headerSize + extraMasks + colorsUsed*4
	stride := ((width*bitsPerPixel + 31) / 32) * 4
	xorBytes := stride * height
	if pixelOffset < 40 || pixelOffset > len(resource) || xorBytes <= 0 || xorBytes > len(resource)-pixelOffset {
		return nil, ErrAvatarInvalidImage
	}
	bitmap := make([]byte, 14+pixelOffset+xorBytes)
	copy(bitmap[14:], resource[:pixelOffset+xorBytes])
	bitmap[0], bitmap[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(bitmap[2:6], uint32(len(bitmap)))
	binary.LittleEndian.PutUint32(bitmap[10:14], uint32(14+pixelOffset))
	binary.LittleEndian.PutUint32(bitmap[14+8:14+12], uint32(height))
	binary.LittleEndian.PutUint32(bitmap[14+20:14+24], uint32(xorBytes))
	decoded, err := bmp.Decode(bytes.NewReader(bitmap))
	return decoded, err
}

func resizeUserAvatar(source image.Image, size int) *image.NRGBA {
	destination := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(destination, destination.Bounds(), source, source.Bounds(), xdraw.Over, nil)
	return destination
}

func writeUserAvatarAssets(directory string, userID int64, variants map[string][]byte) error {
	if userID <= 0 || len(variants) != 5 {
		return errors.New("invalid avatar asset set")
	}
	if err := ensureAvatarDirectory(directory); err != nil {
		return err
	}
	staged := make(map[string]string, len(variants))
	for _, name := range []string{"original", "256", "128", "64", "32"} {
		data, ok := variants[name]
		if !ok || len(data) == 0 {
			for _, temporary := range staged {
				_ = os.Remove(temporary)
			}
			return errors.New("avatar asset set is incomplete")
		}
		file, err := os.CreateTemp(directory, ".avatar-*.tmp")
		if err != nil {
			for _, temporary := range staged {
				_ = os.Remove(temporary)
			}
			return fmt.Errorf("create temporary avatar asset: %w", err)
		}
		if err = file.Chmod(0600); err == nil {
			_, err = file.Write(data)
		}
		if err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(file.Name())
			for _, temporary := range staged {
				_ = os.Remove(temporary)
			}
			return fmt.Errorf("write temporary avatar asset: %w", err)
		}
		staged[name] = file.Name()
	}
	backups := make(map[string]string, len(staged))
	installed := make([]string, 0, len(staged))
	cleanupStaged := func() {
		for _, temporary := range staged {
			_ = os.Remove(temporary)
		}
	}
	rollback := func() {
		for _, target := range installed {
			_ = os.Remove(target)
		}
		for target, backup := range backups {
			_ = os.Rename(backup, target)
		}
		cleanupStaged()
	}
	for _, name := range []string{"original", "256", "128", "64", "32"} {
		target := filepath.Join(directory, fmt.Sprintf("user_%d_%s.png", userID, name))
		if info, err := os.Lstat(target); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				rollback()
				return errors.New("existing avatar asset is not a regular file")
			}
			backup, err := os.CreateTemp(directory, ".avatar-backup-*.tmp")
			if err != nil {
				rollback()
				return fmt.Errorf("stage existing avatar asset: %w", err)
			}
			backupPath := backup.Name()
			if err := backup.Close(); err != nil {
				_ = os.Remove(backupPath)
				rollback()
				return fmt.Errorf("close avatar backup placeholder: %w", err)
			}
			if err := os.Remove(backupPath); err != nil {
				rollback()
				return fmt.Errorf("prepare avatar backup path: %w", err)
			}
			if err := os.Rename(target, backupPath); err != nil {
				rollback()
				return fmt.Errorf("stage existing avatar asset: %w", err)
			}
			backups[target] = backupPath
		} else if !errors.Is(err, os.ErrNotExist) {
			rollback()
			return fmt.Errorf("inspect existing avatar asset: %w", err)
		}
		if err := os.Rename(staged[name], target); err != nil {
			rollback()
			return fmt.Errorf("install avatar asset: %w", err)
		}
		installed = append(installed, target)
		delete(staged, name)
	}
	cleanupStaged()
	for _, backup := range backups {
		if err := os.Remove(backup); err != nil {
			return fmt.Errorf("remove replaced avatar backup: %w", err)
		}
	}
	return nil
}

func ensureAvatarDirectory(directory string) error {
	parent := filepath.Dir(directory)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return fmt.Errorf("create avatar storage parent: %w", err)
	}
	parentInfo, err := os.Lstat(parent)
	if err != nil || parentInfo.Mode()&os.ModeSymlink != 0 || !parentInfo.IsDir() {
		return errors.New("avatar storage parent must be a real directory")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return fmt.Errorf("create avatar directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return fmt.Errorf("inspect avatar directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("avatar directory must be a real directory")
	}
	if err := os.Chmod(directory, 0700); err != nil {
		return fmt.Errorf("protect avatar directory: %w", err)
	}
	return nil
}

func readUserAvatarOriginal(directory string, userID int64) ([]byte, error) {
	return readUserAvatarVariant(directory, userID, "original")
}

func readUserAvatarVariant(directory string, userID int64, variant string) ([]byte, error) {
	if userID <= 0 {
		return nil, errors.New("invalid user ID")
	}
	if variant != "original" && variant != "256" && variant != "128" && variant != "64" && variant != "32" {
		return nil, errors.New("invalid avatar variant")
	}
	if err := ensureAvatarDirectory(directory); err != nil {
		return nil, err
	}
	path := filepath.Join(directory, fmt.Sprintf("user_%d_%s.png", userID, variant))
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 8*1024*1024 {
		return nil, errors.New("avatar asset is not a bounded regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("avatar asset changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(file, 8*1024*1024+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 8*1024*1024 {
		return nil, errors.New("avatar asset exceeds the size limit")
	}
	return data, nil
}

func removeUserAvatarAssets(directory string, userID int64) error {
	if userID <= 0 {
		return errors.New("invalid user ID")
	}
	if _, err := os.Lstat(directory); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := ensureAvatarDirectory(directory); err != nil {
		return err
	}
	var failures []error
	for _, name := range []string{"original", "256", "128", "64", "32", ""} {
		for _, extension := range []string{"png", "jpg", "jpeg", "gif", "bmp", "webp", "ico"} {
			filename := fmt.Sprintf("user_%d.%s", userID, extension)
			if name != "" {
				filename = fmt.Sprintf("user_%d_%s.%s", userID, name, extension)
			}
			path := filepath.Join(directory, filename)
			info, err := os.Lstat(path)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				failures = append(failures, errors.New("avatar asset is not a regular file"))
				continue
			}
			if err := os.Remove(path); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

// GetCurrentUserAvatar returns the current user's avatar info
// Route: GET /api/v1/users/avatar
// @Summary Get avatar
// @Description Get the current user's avatar info.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} map[string]interface{} "Avatar info"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/avatar [get]
func (h *UserPublicHandler) GetCurrentUserAvatar(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	response, err := h.loadCurrentUserAvatar(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_get_avatar_info"))
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// UpdateAvatarRequest represents a request to update avatar settings
type UpdateAvatarRequest struct {
	Type string `json:"type" binding:"required,oneof=gravatar upload"`
}

// UpdateAvatarSettings selects Gravatar or an existing uploaded avatar.
// Route: PATCH /api/v1/users/avatar
// @Summary Update avatar settings
// @Description Select Gravatar or an existing uploaded avatar.
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body UpdateAvatarRequest true "Avatar settings"
// @Success 200 {object} map[string]interface{} "Updated avatar info"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/avatar [patch]
func (h *UserPublicHandler) UpdateAvatarSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req UpdateAvatarRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	response, err := UpdateCurrentUserAvatar(h.DB, user.ID, &req)
	if err != nil {
		if key, ok := avatarValidationKey(err); ok {
			BadRequest(w, r, Translate(r, key))
			return
		}
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_update_avatar"))
		return
	}

	writeJSON(w, http.StatusOK, response)
}

// ResetAvatar resets the user's avatar to Gravatar
// Route: DELETE /api/v1/users/avatar
// @Summary Reset avatar
// @Description Reset avatar to Gravatar default.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} map[string]interface{} "Avatar reset"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/avatar [delete]
func (h *UserPublicHandler) ResetAvatar(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	if err := h.resetCurrentUserAvatar(user.ID); err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_reset_avatar"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message": Translate(r, "success.user.public.avatar_reset_to_gravatar"),
	})
}

// UploadAvatar handles avatar file upload
// Route: POST /api/v1/users/avatar
// Per AI.md PART 34: Max 2MB, PNG/JPG/GIF/WEBP/etc.
// @Summary Upload avatar
// @Description Upload an avatar image (max 2 MB, PNG/JPG/GIF/WEBP).
// @Tags User
// @Security BearerAuth
// @Accept multipart/form-data
// @Produce json
// @Param file formData file true "Avatar image file"
// @Success 200 {object} map[string]interface{} "Upload successful"
// @Failure 400 {object} map[string]interface{} "Bad request or file too large"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/avatar [post]
func (h *UserPublicHandler) UploadAvatar(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUserAvatarBytes+64*1024)
	uploadedFile, header, err := r.FormFile("file")
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.user.public.no_file_uploaded"))
		return
	}
	defer func() { _ = uploadedFile.Close() }()

	if err := h.uploadCurrentUserAvatar(user.ID, &AvatarUploadRequest{
		Filename:    header.Filename,
		Size:        header.Size,
		ContentType: header.Header.Get("Content-Type"),
		File:        uploadedFile,
	}); err != nil {
		if key, ok := avatarValidationKey(err); ok {
			BadRequest(w, r, Translate(r, key))
			return
		}
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_save_avatar"))
		return
	}
	response, err := h.loadCurrentUserAvatar(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_save_avatar"))
		return
	}

	writeJSON(w, http.StatusOK, response)
}

func (h *UserPublicHandler) ServeUserAvatar(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	filename := filepath.Base(r.URL.Path)
	if r.URL.Path != "/uploads/avatars/"+filename || !strings.HasPrefix(filename, "user_") || !strings.HasSuffix(filename, ".png") {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(filename, "user_"), ".png"), "_")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	ownerID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || ownerID <= 0 || strconv.FormatInt(ownerID, 10) != parts[0] {
		http.NotFound(w, r)
		return
	}
	variant := parts[1]
	if variant != "original" && variant != "256" && variant != "128" && variant != "64" && variant != "32" {
		http.NotFound(w, r)
		return
	}
	var visibility, avatarType string
	var avatarURL sql.NullString
	if err := database.QueryRowContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
		`SELECT visibility,avatar_type,avatar_url FROM users WHERE id=? AND is_active=1 AND is_banned=0`, ownerID).
		Scan(&visibility, &avatarType, &avatarURL); err != nil || avatarType != "upload" || !avatarURL.Valid || avatarURL.String != fmt.Sprintf("/uploads/avatars/user_%d_original.png", ownerID) {
		http.NotFound(w, r)
		return
	}
	public := visibility == "public"
	if !public {
		viewer, ok := middleware.GetCurrentUser(r)
		if !ok || viewer.ID != ownerID {
			http.NotFound(w, r)
			return
		}
	}
	data, err := readUserAvatarVariant(h.avatarStorageDirectory(), ownerID, variant)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	digest := sha256.Sum256(data)
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("ETag", fmt.Sprintf("\"%x\"", digest))
	if public {
		w.Header().Set("Cache-Control", "public, max-age=300")
	} else {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if r.Header.Get("If-None-Match") == w.Header().Get("ETag") {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// getExtension returns file extension for content type
func getExtension(contentType string) string {
	switch contentType {
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpg"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	case "image/bmp":
		return "bmp"
	// Both spellings of the icon type are in the upload allowlist above; without
	// these cases an uploaded icon would be stored under a .png name that
	// misdescribes its contents.
	case "image/x-icon", "image/vnd.microsoft.icon":
		return "ico"
	// SVG is never in uploadCurrentUserAvatar's allowedTypes (see the comment
	// there), so this case is unreachable from that call site today. It exists
	// so getExtension's content-type-to-extension mapping stays complete and
	// correct for any other, non-avatar caller that needs it.
	case "image/svg+xml":
		return "svg"
	default:
		return "png"
	}
}

// ChangePasswordRequest represents a password change request
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password" binding:"required"`
	NewPassword     string `json:"new_password" binding:"required,min=8"`
}

// ChangeCurrentUserPassword applies the same password change used by POST /api/v1/users/security/password.
func ChangeCurrentUserPassword(db *database.Store, userID int64, req *ChangePasswordRequest) error {
	h := NewUserPublicHandler(db)
	return h.changeCurrentUserPassword(userID, req)
}

func (h *UserPublicHandler) changeCurrentUserPassword(userID int64, req *ChangePasswordRequest) error {
	if req == nil {
		return fmt.Errorf("invalid request")
	}
	if passwordHasSurroundingWhitespace(req.CurrentPassword) {
		return fmt.Errorf("current password is invalid")
	}

	var passwordHash string
	err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&passwordHash)
	if err != nil {
		return fmt.Errorf("failed to verify current password")
	}

	valid, err := util.VerifyPassword(req.CurrentPassword, passwordHash)
	if err != nil || !valid {
		return fmt.Errorf("current password is incorrect")
	}

	newHash, err := util.HashPassword(req.NewPassword)
	if err != nil {
		return fmt.Errorf("failed to hash new password")
	}

	// updated_at is bound as canonical UTC text rather than as a raw time.Time,
	// which the SQLite driver would serialize in the host's LOCAL zone.
	_, err = database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE users
		SET password_hash = ?, updated_at = ?
		WHERE id = ?
	`, newHash, dbtime.FormatSQLTimestamp(time.Now()), userID)
	if err != nil {
		return fmt.Errorf("failed to update password")
	}

	return nil
}

// ChangePassword allows authenticated user to change their password
// Route: POST /api/v1/users/security/password
// @Summary Change password
// @Description Change the current user's password.
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body ChangePasswordRequest true "Current and new password"
// @Success 200 {object} map[string]interface{} "Password changed"
// @Failure 400 {object} map[string]interface{} "Validation error"
// @Failure 401 {object} map[string]interface{} "Wrong current password or not authenticated"
// @Router /api/v1/users/security/password [post]
func (h *UserPublicHandler) ChangePassword(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req ChangePasswordRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	if err := h.changeCurrentUserPassword(user.ID, &req); err != nil {
		if err.Error() == "current password is incorrect" {
			Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
			return
		}
		InternalError(w, r, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message": Translate(r, "success.user.public.password_changed_successfully"),
	})
}

// ChangePasswordForm handles the no-JavaScript password form with PRG feedback.
func (h *UserPublicHandler) ChangePasswordForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/profile", http.StatusSeeOther)
		return
	}
	if r.PostForm.Get("new_password") != r.PostForm.Get("confirm_password") {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/profile", http.StatusSeeOther)
		return
	}
	if len(r.PostForm.Get("new_password")) < 8 {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/profile", http.StatusSeeOther)
		return
	}
	req := &ChangePasswordRequest{
		CurrentPassword: r.PostForm.Get("current_password"),
		NewPassword:     r.PostForm.Get("new_password"),
	}
	if err := h.changeCurrentUserPassword(user.ID, req); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, "/users/profile", http.StatusSeeOther)
}

// ChangeEmail allows an authenticated user to change their email address.
// The new email is marked unverified until the user completes email verification.
func (h *UserPublicHandler) ChangeEmail(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req struct {
		NewEmail        string `json:"new_email" binding:"required,email"`
		CurrentPassword string `json:"current_password" binding:"required"`
		TwoFactorCode   string `json:"two_factor_code,omitempty"`
	}
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	// PART 34 stores and compares email case-insensitively, so the address is
	// normalized before it is used for the uniqueness check or the write.
	// Comparing the raw input would let "Foo@Bar.com" claim an address already
	// held as "foo@bar.com".
	newEmail := util.NormalizeEmail(req.NewEmail)
	if err := util.ValidateEmail(newEmail); err != nil {
		BadRequest(w, r, Translate(r, "errors.user.public.invalid_email_format"))
		return
	}
	if err := util.ValidateEmailWithBlocklist(newEmail); err != nil {
		BadRequest(w, r, Translate(r, "errors.user.public.email_address_not_allowed"))
		return
	}

	// Verify current password before allowing email change
	var passwordHash string
	var twoFactorEnabled bool
	var twoFactorSecret sql.NullString
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT password_hash,
			CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active') THEN 1 ELSE 0 END,
			(SELECT secret FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active')
		 FROM users WHERE id = ?`,
		user.ID,
	).Scan(&passwordHash, &twoFactorEnabled, &twoFactorSecret); err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_verify_credentials"))
		return
	}
	if passwordHasSurroundingWhitespace(req.CurrentPassword) {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return
	}
	valid, err := util.VerifyPassword(req.CurrentPassword, passwordHash)
	if err != nil || !valid {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return
	}

	// PART 34: the account email is the security email, so changing it requires
	// current password AND 2FA when 2FA is enabled - a stolen session alone must
	// not be able to redirect password resets to an attacker's mailbox.
	if twoFactorEnabled {
		if strings.TrimSpace(req.TwoFactorCode) == "" {
			Unauthorized(w, r, Translate(r, "errors.user.public.two_factor_code_required"))
			return
		}
		secret, decryptErr := models.DecryptTwoFactorSecret(twoFactorSecret.String)
		if decryptErr != nil {
			InternalError(w, r, Translate(r, "errors.user.public.failed_to_verify_credentials"))
			return
		}
		codeValid, verifyErr := util.VerifyTOTP(secret, strings.TrimSpace(req.TwoFactorCode))
		if verifyErr != nil || !codeValid {
			Unauthorized(w, r, Translate(r, "errors.user.public.invalid_two_factor_code"))
			return
		}
	}

	// Check the new email is not already in use
	var existing int64
	err = database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `SELECT id FROM users WHERE email = ? AND id != ?`, newEmail, user.ID).Scan(&existing)
	if err == nil {
		Conflict(w, r, Translate(r, "errors.user.public.email_address_is_already_in_use"))
		return
	}
	if err != sql.ErrNoRows {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_verify_credentials"))
		return
	}

	if requiresEmailVerification() {
		verification, err := (&models.UserEmailVerificationModel{Store: h.DB}).CreateVerificationForPurpose(user.ID, newEmail, "account")
		if err != nil {
			InternalError(w, r, Translate(r, "errors.user.public.failed_to_update_email"))
			return
		}
		if err := sendUserEmailVerification(r, newEmail, verification); err != nil {
			log.Printf("email change verification delivery failed: %v", err)
			InternalError(w, r, Translate(r, "errors.user.public.failed_to_update_email"))
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]interface{}{
			"status": "pending_verification",
		})
		return
	}

	// Apply the email immediately only when verification is disabled.
	// updated_at is bound as canonical UTC text rather than produced by SQL's
	// CURRENT_TIMESTAMP, which yields a different type and zone on PostgreSQL,
	// MySQL and SQL Server than it does on SQLite.
	if _, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		`UPDATE users SET email = ?, email_verified = 1, updated_at = ? WHERE id = ?`,
		newEmail, dbtime.FormatSQLTimestamp(time.Now()), user.ID,
	); err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_update_email"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message": Translate(r, "success.user.public.email_address_updated_please_verify_your_new"),
	})
}

// DeleteAccount permanently deletes the authenticated user's account.
// Requires current password and the literal string "DELETE" as confirmation.
func (h *UserPublicHandler) DeleteAccount(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req struct {
		CurrentPassword string `json:"current_password" binding:"required"`
		Confirm         string `json:"confirm" binding:"required"`
	}
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	if req.Confirm != "DELETE" {
		BadRequest(w, r, Translate(r, "errors.user.public.confirmation_must_be_delete"))
		return
	}
	if passwordHasSurroundingWhitespace(req.CurrentPassword) {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return
	}

	// Verify password before allowing deletion
	var passwordHash string
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `SELECT password_hash FROM users WHERE id = ?`, user.ID).Scan(&passwordHash); err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_verify_credentials"))
		return
	}
	valid, err := util.VerifyPassword(req.CurrentPassword, passwordHash)
	if err != nil || !valid {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return
	}

	// Delete the account (cascades to sessions, preferences, locations, etc.)
	userModel := &models.UserModel{Store: h.DB}
	if err := userModel.DeleteUserAccount(user.ID); err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_delete_account"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message": Translate(r, "success.user.public.account_deleted_successfully"),
	})
}
