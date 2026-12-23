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
	inventory := g.Group("/inventory")
	handlePermissionRoute(inventory, http.MethodGet, "/platforms", authz.ChannelRead, controller.InventoryOverview)
	handlePermissionRoute(inventory, http.MethodGet, "/policies/:scope", authz.ChannelRead, controller.InventoryPolicy)
	handlePermissionRoute(inventory, http.MethodPut, "/policies/:scope", authz.ChannelWrite, controller.InventoryPolicy)
	handlePermissionRoute(inventory, http.MethodGet, "/:kind", authz.ChannelRead, controller.InventoryHistory)
	handlePermissionRoute(inventory, http.MethodPost, "/deliveries/:id/resolve", authz.ChannelOperate, controller.ResolveInventory)
	handlePermissionRoute(g, http.MethodGet, "/candidates", authz.ChannelRead, controller.Candidates)
	handlePermissionRoute(g, http.MethodGet, "/candidates/history", authz.ChannelRead, controller.CandidateHistory)
	handlePermissionRoute(g, http.MethodPost, "/candidates", authz.ChannelWrite, controller.EditCandidate)
	handlePermissionRoute(g, http.MethodPost, "/candidates/import", authz.ChannelWrite, controller.ImportCandidateTests)
	handlePermissionRoute(g, http.MethodPost, "/candidates/test", authz.ChannelOperate, controller.RunCandidateTest)
	handlePermissionRoute(g, http.MethodGet, "", authz.ChannelRead, controller.GetUpstreamEvaluation)
	handlePermissionRoute(g, http.MethodPost, "/sync", authz.ChannelOperate, controller.RefreshUpstream)
	handlePermissionRoute(g, http.MethodPost, "/review", authz.ChannelWrite, controller.SaveUpstreamReview)
}
