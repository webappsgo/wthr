package service

import (
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
)

// AdminInviteService handles anonymous, owner-bound admin invitations.
type AdminInviteService struct {
	Store       *database.Store
	InviteModel *model.AdminInviteModel
	AdminModel  *model.AdminModel
}

// NewAdminInviteService creates an anonymous admin invite service.
func NewAdminInviteService(db *database.Store, _ string, _ *SMTPService) *AdminInviteService {
	return &AdminInviteService{
		Store:       db,
		InviteModel: &model.AdminInviteModel{Store: db},
		AdminModel:  &model.AdminModel{Store: db},
	}
}

// CreateAnonymousInvite issues an owner-bound admin invite with no recipient data.
func (s *AdminInviteService) CreateAnonymousInvite(invitedByID int64, expiresAt time.Time, maxUses int) (*model.AdminInvite, error) {
	if _, err := s.AdminModel.GetByID(invitedByID); err != nil {
		return nil, fmt.Errorf("invite owner not found")
	}
	return s.InviteModel.CreateAnonymousInvite(invitedByID, expiresAt, maxUses)
}

// AcceptAnonymousInvite creates an admin with caller-supplied identity and password.
func (s *AdminInviteService) AcceptAnonymousInvite(token, username, email, password string) (*model.Admin, error) {
	return s.InviteModel.CompleteAnonymousInvite(token, username, email, password)
}

// VerifyInvite checks whether an admin invite token is valid.
func (s *AdminInviteService) VerifyInvite(token string) (*model.AdminInvite, error) {
	invite, err := s.InviteModel.GetInvite(token)
	if err != nil {
		return nil, fmt.Errorf("invalid invite token")
	}

	// Reject consumed or revoked links without exposing which condition applied.
	if invite.RevokedAt != nil || invite.MaxUses > 0 && invite.UseCount >= invite.MaxUses || invite.UsedAt != nil {
		return nil, fmt.Errorf("invite token has already been used")
	}

	if time.Now().After(invite.ExpiresAt) {
		return nil, fmt.Errorf("invite token has expired")
	}

	return invite, nil
}
