package handlers

import (
	"net/http"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/apperrors"

	"github.com/gin-gonic/gin"
)

// AdminLogoutHandler revokes the admin session on the server. Access tokens carry
// the user's session_version, so bumping it invalidates every token issued to
// this admin (all devices) before their expiry.
func AdminLogoutHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor := adminActor(c)
		tx, err := db.Pool.Begin(c)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		defer tx.Rollback(c)
		var userID int
		if err := tx.QueryRow(c, "UPDATE users SET session_version=session_version+1 WHERE email=$1 AND role='admin' RETURNING id", actor).Scan(&userID); err != nil {
			handleAdminLookupErr(c, err, "admin not found")
			return
		}
		if err := writeAuditTx(c, tx, actor, "admin_logout", "user", userID, gin.H{"revoked": "all_sessions"}); err != nil {
			apperrors.Internal(c)
			return
		}
		if err := tx.Commit(c); err != nil {
			apperrors.Internal(c)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatus(http.StatusNoContent)
	}
}
