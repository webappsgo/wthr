package route

import "time"

// AdminRoleRequest creates or updates a custom server role.
type AdminRoleRequest struct {
	Name        string    `json:"name"`
	Permissions *[]string `json:"permissions"`
}

// AdminRoleDeleteRequest selects the role that receives users of a deleted role.
type AdminRoleDeleteRequest struct {
	ReplacementRoleID string `json:"replacement_role_id"`
}

// AdminRoleResponse is the administrator API representation of a server role.
type AdminRoleResponse struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Permissions []string  `json:"permissions"`
	Builtin     bool      `json:"builtin"`
	UserCount   int       `json:"user_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AdminRolesResponse lists the server roles.
type AdminRolesResponse struct {
	Roles []AdminRoleResponse `json:"roles"`
}

// AdminRoleCreatedResponse is the data payload returned after role creation.
type AdminRoleCreatedResponse struct {
	ID      string            `json:"id"`
	Message string            `json:"message"`
	Role    AdminRoleResponse `json:"role"`
}

// AdminRoleDeletedResponse is the data payload returned after role deletion.
type AdminRoleDeletedResponse struct {
	Message string `json:"message"`
}
