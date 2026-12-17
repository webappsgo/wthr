package route

import (
	"io"
	"time"
)

// PublicUserProfile is the filtered public profile returned by the user API.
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

// AvatarInfo contains the avatar kind and its generated size variants.
type AvatarInfo struct {
	Type string            `json:"type"`
	URLs map[string]string `json:"urls"`
}

// AvatarResponse is the current user's avatar response.
type AvatarResponse struct {
	Type string            `json:"type"`
	URLs map[string]string `json:"urls"`
}

// AvatarUploadRequest carries validated multipart upload data to the avatar service.
type AvatarUploadRequest struct {
	Filename    string
	Size        int64
	ContentType string
	File        io.Reader
}

// UpdateAvatarRequest selects an existing upload or Gravatar.
type UpdateAvatarRequest struct {
	Type string `json:"type" binding:"required,oneof=gravatar upload"`
}

// ChangePasswordRequest carries current and new password values.
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password" binding:"required"`
	NewPassword     string `json:"new_password" binding:"required"`
}
