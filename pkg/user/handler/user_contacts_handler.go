package user_handler

import (
	"errors"
	"net/http"

	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	user_service "github.com/evolution-foundation/evolution-go/pkg/user/service"
	"github.com/gin-gonic/gin"
)

// AddContact adds a contact to the authenticated WhatsApp account.
// @Summary Add a contact to the WhatsApp address book
// @Description Saves a name for an international phone number. An existing contact is preserved. Success reports what the instance reads from WhatsApp app state.
// @Tags User
// @Accept json
// @Produce json
// @Param apikey header string true "Instance token"
// @Param contact body user_service.AddContactRequest true "Phone digits with country and area code, and contact name"
// @Success 200 {object} gin.H "data.status is saved or already_saved"
// @Failure 400 {object} gin.H "Invalid contact"
// @Failure 401 {object} gin.H "Invalid instance token"
// @Failure 502 {object} gin.H "Contact save unconfirmed"
// @Failure 503 {object} gin.H "Contact book unavailable"
// @Router /user/contacts [post]
func (u *userHandler) AddContact(ctx *gin.Context) {
	instance, ok := ctx.MustGet("instance").(*instance_model.Instance)
	if !ok {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "contact_book_unavailable"})
		return
	}
	ctx.Request.Body = http.MaxBytesReader(ctx.Writer, ctx.Request.Body, 2048)
	var data user_service.AddContactRequest
	if err := ctx.ShouldBindJSON(&data); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid_contact"})
		return
	}
	status, err := u.userService.AddContact(ctx.Request.Context(), data, instance)
	switch {
	case errors.Is(err, user_service.ErrInvalidUserRequest):
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid_contact"})
	case errors.Is(err, user_service.ErrContactBookUnavailable):
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "contact_book_unavailable"})
	case err != nil:
		ctx.JSON(http.StatusBadGateway, gin.H{"error": "contact_save_unconfirmed"})
	default:
		ctx.JSON(http.StatusOK, gin.H{"message": "success", "data": gin.H{"status": status}})
	}
}
