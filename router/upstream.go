package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

	"github.com/gin-gonic/gin"
)

func registerUpstreamRoutes(apiRouter *gin.RouterGroup) {
	g := apiRouter.Group("/upstream", middleware.AdminAuth(), middleware.DisableCache())
	handlePermissionRoute(g, http.MethodGet, "", authz.ChannelRead, controller.GetUpstreamEvaluation)
	handlePermissionRoute(g, http.MethodPost, "/sync", authz.ChannelOperate, controller.RefreshUpstream)
	handlePermissionRoute(g, http.MethodPost, "/review", authz.ChannelWrite, controller.SaveUpstreamReview)
}
