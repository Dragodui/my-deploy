package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"strconv"
	"strings"

	"github.com/dragodui/my-deploy/internal/gateway"
	"github.com/dragodui/my-deploy/internal/shared/auth"
	sharedhttp "github.com/dragodui/my-deploy/internal/shared/http"
)

func healthCheck(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("OK"))
}

// jwtToUserID validates JWT and sets X-User-ID header for downstream services
func jwtToUserID(jwtSecret string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if header == "" {
			http.Error(w, "missing authorization header", http.StatusUnauthorized)
			return
		}

		parts := strings.SplitN(header, " ", 2)
		if len(parts) != 2 || parts[0] != "Bearer" {
			http.Error(w, "invalid authorization header", http.StatusUnauthorized)
			return
		}

		userID, err := auth.ValidateToken(parts[1], jwtSecret)
		if err != nil {
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}

		r.Header.Set("X-User-ID", userID)
		next.ServeHTTP(w, r)
	})
}

// stripIdentity removes X-User-ID sent by clients. Downstream services trust
// this header, so only jwtToUserID may set it.
func stripIdentity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("X-User-ID")
		next.ServeHTTP(w, r)
	})
}

func main() {
	cfg := gateway.LoadConfig()

	authProxy := httputil.NewSingleHostReverseProxy(cfg.AuthURL)
	agentProxy := httputil.NewSingleHostReverseProxy(cfg.AgentURL)
	deployProxy := httputil.NewSingleHostReverseProxy(cfg.DeployURL)
	templateProxy := httputil.NewSingleHostReverseProxy(cfg.TemplateURL)

	mux := http.NewServeMux()

	// health
	mux.HandleFunc("GET /health", healthCheck)

	// auth routes
	mux.Handle("/api/auth/", authProxy)
	mux.Handle("GET /api/me", jwtToUserID(cfg.JWTSecret, authProxy))

	// agent routes
	mux.Handle("POST /api/agent", jwtToUserID(cfg.JWTSecret, agentProxy))
	mux.Handle("GET /api/agents", jwtToUserID(cfg.JWTSecret, agentProxy))
	mux.Handle("POST /api/agent/bootstrap", jwtToUserID(cfg.JWTSecret, agentProxy))
	mux.Handle("GET /api/install/agent/meta", jwtToUserID(cfg.JWTSecret, gateway.InstallMetaHandler(cfg)))
	mux.Handle("POST /api/install/agent/config", gateway.InstallConfigHandler(cfg))
	mux.Handle("GET /install/agent.sh", gateway.InstallScriptHandler(cfg))

	// agent websocket
	mux.Handle("GET /ws/agent", gateway.WSProxy(cfg.AgentURL))

	// deploy routes
	mux.Handle("POST /api/deployments", jwtToUserID(cfg.JWTSecret, deployProxy))
	mux.Handle("GET /api/deployments", jwtToUserID(cfg.JWTSecret, deployProxy))
	mux.Handle("GET /api/deployments/", jwtToUserID(cfg.JWTSecret, deployProxy))
	mux.Handle("DELETE /api/deployments/", jwtToUserID(cfg.JWTSecret, deployProxy))
	mux.Handle("POST /api/deployments/", jwtToUserID(cfg.JWTSecret, deployProxy))
	mux.Handle("PATCH /api/deployments/", jwtToUserID(cfg.JWTSecret, deployProxy))

	// template routes
	mux.Handle("GET /api/templates", jwtToUserID(cfg.JWTSecret, templateProxy))

	// deploy logs websocket (the CLI sends its JWT in the Authorization header)
	mux.Handle("GET /ws/logs/", jwtToUserID(cfg.JWTSecret, gateway.WSProxy(cfg.DeployURL)))

	log.Printf("gateway starting on port %d", cfg.Port)
	if err := sharedhttp.NewServer(":"+strconv.Itoa(cfg.Port), stripIdentity(mux)).ListenAndServe(); err != nil {
		log.Fatalf("failed to start http server: %v", err)
	}
}
