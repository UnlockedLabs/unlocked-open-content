package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/UnlockedLabs/unlocked-contracts/features"
	"github.com/UnlockedLabs/unlocked-contracts/permissions"
	"github.com/sirupsen/logrus"
)

// The router puts each route behind the same checks core ran on it before
// the move (EN-205), in the same order and with the same answers: the login
// session and CSRF token, then the department admin check, then the admin
// check, then the route's features. An admin route can also name a screen,
// checked last.

// route is one HTTP route and who may call it.
type route struct {
	Pattern string
	Handler http.Handler
	// Access is who may call the route. The zero value is anyUser.
	Access accessLevel
	// Features turns the route off unless every listed feature is enabled for
	// the caller.
	Features []features.Access
	// Screen and Action, when set, are what the caller's groups must allow.
	// They work only on admin routes.
	Screen permissions.Screen
	Action permissions.Action
}

// accessLevel is who may call a route.
type accessLevel int

const (
	// anyUser is any logged-in user.
	anyUser accessLevel = iota
	// admin is any admin: facility, department or system.
	admin
	// deptAdmin is the admins who see every facility: department and system
	// admins, and admins at an A location such as Central Office.
	deptAdmin
)

// newRouter serves routes, each behind requireLogin and its access and
// feature checks, and records each one's metrics. requireLogin checks the
// session and puts the caller's identity.Claims in the request's context, as
// identity.SessionChecker's Require does.
func newRouter(routes []route, requireLogin func(http.Handler) http.Handler) http.Handler {
	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.Handle(rt.Pattern, observe(rt.Pattern, requireLogin(guard(rt))))
	}
	return securityHeaders(mux)
}

// guard runs rt's access, feature and screen checks before its handler.
func guard(rt route) http.Handler {
	h := rt.Handler
	if rt.Screen != "" {
		if rt.Access == anyUser {
			panic(fmt.Sprintf("route %q: a screen works only on admin routes", rt.Pattern))
		}
		h = requirePermission(rt)
	}
	h = requireFeatures(h, rt.Features)
	switch rt.Access {
	case anyUser:
		return h
	case admin:
		return requireAdmin(h)
	case deptAdmin:
		return requireDeptAdmin(requireAdmin(h))
	default:
		// Routes are built once at startup, so an unknown level stops the
		// server instead of leaving a route open.
		panic(fmt.Sprintf("route %q: unknown access level %d", rt.Pattern, rt.Access))
	}
}

// requireDeptAdmin passes admins who see every facility. Its answer is core's
// route resolver's: plain text, not JSON.
func requireDeptAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := claimsFrom(r)
		if !claims.CanSwitchFacility() {
			logrus.WithFields(logrus.Fields{
				"handler":     "authMiddleware",
				"method":      r.Method,
				"path":        r.URL.Path,
				"user_id":     claims.UserID,
				"facility_id": claims.FacilityID,
			}).Warn("route resolver denied access to resource")
			http.Error(w, "User is not allowed to view this resource", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// permissionDenied names the permission a caller's groups don't give them,
// as core and Programs name it.
type permissionDenied struct {
	Screen permissions.Screen `json:"screen"`
	Action permissions.Action `json:"action"`
}

// requirePermission answers 403 when the caller's groups don't allow rt's
// action on its screen. An unknown screen or action stops startup instead of
// going unchecked.
func requirePermission(rt route) http.Handler {
	validActions := []permissions.Action{permissions.View, permissions.Add, permissions.Edit, permissions.Delete}
	if !slices.Contains(permissions.All, rt.Screen) || !slices.Contains(validActions, rt.Action) {
		panic(fmt.Sprintf("route %q: unknown screen %q or action %q", rt.Pattern, rt.Screen, rt.Action))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(w, r, rt.Screen, rt.Action) {
			return
		}
		rt.Handler.ServeHTTP(w, r)
	})
}

// allowed reports whether the caller's groups allow action on screen, and
// answers 403 when they don't.
func allowed(w http.ResponseWriter, r *http.Request, screen permissions.Screen, action permissions.Action) bool {
	claims := claimsFrom(r)
	if claims.Can(screen, action) {
		return true
	}
	logrus.WithFields(logrus.Fields{
		"handler":     "requirePermission",
		"method":      r.Method,
		"path":        r.URL.Path,
		"screen":      screen,
		"action":      action,
		"user_id":     claims.UserID,
		"facility_id": claims.FacilityID,
	}).Warn("permission denied")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	body := resource[permissionDenied]{Message: "You don't have permission to do this", Data: permissionDenied{Screen: screen, Action: action}}
	if err := json.NewEncoder(w).Encode(body); err != nil {
		logrus.Error("error writing permission denied response: ", err)
	}
	return false
}

func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !claimsFrom(r).IsAdmin() {
			errorResponse(w, http.StatusUnauthorized, "Unauthorized - not admin")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requireFeatures(next http.Handler, required []features.Access) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims := claimsFrom(r)
		if !claims.HasFeature(required...) {
			logrus.WithFields(logrus.Fields{
				"handler":           "checkFeatureAccessMiddleware",
				"method":            r.Method,
				"path":              r.URL.Path,
				"required_features": required,
				"user_id":           claims.UserID,
				"facility_id":       claims.FacilityID,
				"feature_access":    claims.FeatureAccess,
			}).Warn("feature not enabled for user")
			errorResponse(w, http.StatusUnauthorized, "Feature not enabled")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeaders sets core's security headers. The proxies' pages open in
// the app's iframe, so only they may be framed, and only by the app.
func securityHeaders(next http.Handler) http.Handler {
	dev := os.Getenv("APP_ENV") == "dev"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/proxy/") {
			w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		} else {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !dev {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}
