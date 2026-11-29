package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	controlcrypto "xzitpocket-control/internal/crypto"
	"xzitpocket-control/internal/store/sqlite"
)

// AdminLogin authenticates any configured administrator key.
func (a *App) AdminLogin(ctx context.Context, key string) (string, AdminPrincipal, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", AdminPrincipal{}, Err("invalid_credentials", "管理密钥错误", http.StatusUnauthorized)
	}
	admins, err := a.Store.ListAdmins(ctx)
	if err != nil {
		return "", AdminPrincipal{}, err
	}
	var admin sqlite.Admin
	for _, candidate := range admins {
		if candidate.DisabledAt != nil {
			continue
		}
		if controlcrypto.Argon2idVerify(candidate.PasswordHash, key) {
			admin = candidate
			break
		}
	}
	if admin.ID == "" {
		return "", AdminPrincipal{}, Err("invalid_credentials", "管理密钥错误", http.StatusUnauthorized)
	}
	token, err := controlcrypto.NewToken(32)
	if err != nil {
		return "", AdminPrincipal{}, err
	}
	now := time.Now().UTC()
	expires := now.Add(12 * time.Hour)
	if err := a.Store.CreateAdminSession(ctx, admin.ID, controlcrypto.HashToken(a.cfg().TokenPepper, token), expires, now); err != nil {
		return "", AdminPrincipal{}, err
	}
	_ = a.Store.TouchAdmin(ctx, admin.ID, now)
	_ = a.Store.AddAudit(ctx, admin.ID, "admin_login", "admin", admin.ID, "{}", now)
	admin.LastLoginAt = now
	return token, AdminPrincipal{Admin: admin, Token: token}, nil
}

// AdminView is the current administrator's identity and permissions.
type AdminView struct {
	Name        string `json:"name"`
	Permissions string `json:"permissions"`
}

func (a *App) AdminMe(p AdminPrincipal) AdminView {
	return AdminView{Name: p.Admin.Name, Permissions: p.Admin.Permissions}
}

func (a *App) RevokeAdmin(ctx context.Context, p AdminPrincipal) error {
	now := time.Now().UTC()
	if err := a.Store.RevokeAdminSession(ctx, p.Session.ID, now); err != nil {
		return err
	}
	_ = a.Store.AddAudit(ctx, p.Admin.ID, "admin_logout", "admin", p.Admin.ID, "{}", now)
	return nil
}

type UserListView struct {
	sqlite.UserListItem
	StudentID string `json:"student_id,omitempty"`
}

func (a *App) ListUsers(ctx context.Context, limit, offset int, status, search, empty, sort, order string) ([]UserListView, int, error) {
	limit = clampLimit(limit)
	if offset < 0 {
		offset = 0
	}
	sort, order, err := normalizeUserListSort(sort, order)
	if err != nil {
		return nil, 0, err
	}
	users, err := a.Store.ListUsers(ctx, identityProvider, limit, offset, status, search, empty, sort, order)
	if err != nil {
		return nil, 0, err
	}
	count, err := a.Store.CountUsers(ctx, status, search, empty)
	if err != nil {
		return nil, 0, err
	}
	encryptionKey := a.cfg().EncryptionKey
	var views []UserListView
	for _, user := range users {
		studentID, _ := controlcrypto.Decrypt(encryptionKey, user.StudentIDCiphertext)
		views = append(views, UserListView{UserListItem: user, StudentID: studentID})
	}
	return views, count, nil
}

func normalizeUserListSort(sort, order string) (string, string, error) {
	sort = strings.TrimSpace(sort)
	if sort == "" {
		sort = "last_login_at"
	}
	if !sqlite.ValidUserListSort(sort) {
		return "", "", Err("invalid_user_sort", "排序字段无效", http.StatusBadRequest)
	}
	order = strings.ToLower(strings.TrimSpace(order))
	if order == "" {
		order = "desc"
	}
	if order != "asc" && order != "desc" {
		return "", "", Err("invalid_user_sort", "排序方向无效", http.StatusBadRequest)
	}
	return sort, order, nil
}

type UserDetail struct {
	User      UserView     `json:"user"`
	StudentID string       `json:"student_id,omitempty"`
	Devices   []DeviceView `json:"devices"`
}

func (a *App) GetUserDetail(ctx context.Context, id string) (UserDetail, error) {
	u, err := a.Store.GetUser(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return UserDetail{}, ErrNotFound
	}
	if err != nil {
		return UserDetail{}, err
	}
	identity, err := a.Store.GetIdentityByUser(ctx, id, identityProvider)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return UserDetail{}, err
	}
	studentID := ""
	alias := ""
	if identity.UserID != "" {
		alias = identity.StudentAlias
		studentID, _ = controlcrypto.Decrypt(a.cfg().EncryptionKey, identity.StudentIDCiphertext)
	}
	devices, err := a.Store.ListUserDevices(ctx, id)
	if err != nil {
		return UserDetail{}, err
	}
	return UserDetail{User: toUserView(u, alias), StudentID: studentID, Devices: userDevicesView(devices)}, nil
}

func clampLimit(v int) int {
	if v <= 0 {
		return 50
	}
	if v > 200 {
		return 200
	}
	return v
}

func (a *App) ListDevices(ctx context.Context, limit, offset int, sort, order string) ([]DeviceView, int, error) {
	limit = clampLimit(limit)
	if offset < 0 {
		offset = 0
	}
	devices, err := a.Store.ListDevices(ctx, limit, offset, sort, order)
	if err != nil {
		return nil, 0, err
	}
	count, err := a.Store.CountDevices(ctx)
	if err != nil {
		return nil, 0, err
	}
	out := make([]DeviceView, 0, len(devices))
	for _, d := range devices {
		out = append(out, toDeviceView(d))
	}
	return out, count, nil
}

func (a *App) ListRisk(ctx context.Context, limit, offset int, acknowledged *bool, sort, order string) ([]sqlite.RiskEvent, int, error) {
	return a.Store.ListRiskEvents(ctx, clampLimit(limit), max0(offset), acknowledged, sort, order)
}
func max0(v int) int {
	if v < 0 {
		return 0
	}
	return v
}
func (a *App) AcknowledgeRisk(ctx context.Context, id string) error {
	if err := a.Store.AcknowledgeRiskEvent(ctx, id, time.Now().UTC()); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

func (a *App) ClearRisk(ctx context.Context, actor string) (int64, error) {
	count, err := a.Store.ClearRiskEvents(ctx)
	if err != nil {
		return 0, err
	}
	_ = a.Store.AddAudit(ctx, actor, "risk_clear", "risk_events", "all", controlcrypto.JSON(map[string]any{"deleted": count}), time.Now().UTC())
	return count, nil
}

func (a *App) SetDeviceStatus(ctx context.Context, id, status, actor string) error {
	status = strings.TrimSpace(status)
	if status != "active" && status != "revoked" {
		return Err("invalid_device_status", "设备状态无效", http.StatusBadRequest)
	}
	if _, err := a.Store.GetDeviceByID(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	now := time.Now().UTC()
	revoked := status == "revoked"
	if err := a.Store.SetDeviceRevoked(ctx, id, revoked, now); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if revoked {
		if err := a.Store.RevokeDeviceSessions(ctx, id, now); err != nil {
			return err
		}
	}
	action := "device_restore"
	if revoked {
		action = "device_revoke"
	}
	_ = a.Store.AddAudit(ctx, actor, action, "device", id, "{}", now)
	return nil
}
func (a *App) ListAudit(ctx context.Context, limit, offset int, sort, order string) ([]sqlite.AuditLog, int, error) {
	return a.Store.ListAudit(ctx, clampLimit(limit), max0(offset), sort, order)
}
func (a *App) SetUserStatus(ctx context.Context, id, status, actor string) error {
	status = strings.TrimSpace(status)
	if status != "active" && status != "disabled" {
		return Err("invalid_user_status", "用户状态无效", http.StatusBadRequest)
	}
	if _, err := a.Store.GetUser(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if err := a.Store.SetUserStatus(ctx, id, status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	now := time.Now().UTC()
	if status == "disabled" {
		if err := a.Store.RevokeUserSessions(ctx, id, now); err != nil {
			return err
		}
	}
	return a.Store.AddAudit(ctx, actor, "user_status_change", "user", id, controlcrypto.JSON(map[string]string{"status": status}), now)
}
