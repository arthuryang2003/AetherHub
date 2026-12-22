package core

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type paymentProvider struct {
	ID string `json:"id"`
	Available bool `json:"available"`
	Reason string `json:"reason"`
}

// A provider cannot be enabled by a flag or credentials alone: there is no
// verified checkout/receipt integration in this preview, and no callback route.
func paymentProviders(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"items": []paymentProvider{
		{ID: "wechat_pay", Reason: "verified_integration_unavailable"},
		{ID: "alipay", Reason: "verified_integration_unavailable"},
		{ID: "usdc", Reason: "verified_integration_unavailable"},
	}})
}
