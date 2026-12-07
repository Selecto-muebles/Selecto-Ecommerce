package handlers

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"Selecto-Ecommerce/internal/config"
	"Selecto-Ecommerce/internal/infrastructure/database"
	mailinfra "Selecto-Ecommerce/internal/infrastructure/email"
	"Selecto-Ecommerce/internal/shared/apperrors"

	"github.com/gin-gonic/gin"
)

// registrationAccepted is the only answer /register gives for a valid request,
// whether the address was new or already registered.
var registrationAccepted = gin.H{"message": "user created", "verification_required": true}

// answerExistingRegistration handles a registration for an address that already
// has an account: the owner gets a notice (throttled per recipient) and the
// caller gets the same answer as a new registration, so /register cannot be
// used to find out which addresses are customers.
func answerExistingRegistration(c *gin.Context, db *database.DB, cfg *config.Config, email string, notifiers ...mailinfra.DispatchNotifier) {
	outboxID, err := enqueueAccountExistsNotice(c, db, cfg, email)
	if err != nil {
		apperrors.Internal(c)
		return
	}
	mailinfra.NotifyAfterCommit(c.Request.Context(), outboxID, notifiers...)
	c.JSON(http.StatusOK, registrationAccepted)
}

func enqueueAccountExistsNotice(ctx context.Context, db *database.DB, cfg *config.Config, email string) (int64, error) {
	throttled, err := recipientMailThrottled(ctx, db.Pool, email, "account_exists")
	if err != nil || throttled {
		return 0, err
	}
	key := fmt.Sprintf("account-exists:%s:%d", hashAccountToken(email)[:24], time.Now().Unix()/60)
	return mailinfra.EnqueueReturningID(ctx, db.Pool, key, email, "account_exists", gin.H{
		"login_url": cfg.StorefrontURL + "/login", "reset_url": cfg.StorefrontURL + "/olvide-contrasena",
	})
}
