package handler

import (
	"net/http"
	"strconv"

	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func auditSecurityPolicyUpdated(r *http.Request, policy string) {
	value, ok := reqctx.GetValue(r.Context(), "auditLogger")
	logger, valid := value.(*service.AuditLogger)
	if !ok || !valid || logger == nil {
		return
	}
	_ = logger.LogSuccess("config.updated", "configuration", "admin", strconv.FormatInt(int64(AdminID(r)), 10), util.TrustedGetClientIP(r), map[string]interface{}{
		"key": "web.security.policy", "byte_length": len(policy),
	})
}
