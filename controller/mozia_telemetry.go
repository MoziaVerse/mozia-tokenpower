package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// GetMoziaTelemetryStatus returns live gateway telemetry queue/delivery health metrics.
func GetMoziaTelemetryStatus(c *gin.Context) {
	stats := middleware.DefaultMoziaTelemetry().Stats()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    stats,
	})
}

// SyncMoziaTelemetryPolicy triggers an immediate policy refresh from Mozia ERP.
func SyncMoziaTelemetryPolicy(c *gin.Context) {
	rt := middleware.DefaultMoziaTelemetry()
	err := rt.SyncPolicyOnce(c.Request.Context())
	stats := rt.Stats()
	if err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": err.Error(),
			"data":    stats,
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    stats,
	})
}
