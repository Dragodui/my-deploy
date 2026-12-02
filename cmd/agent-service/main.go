package main

import (
	"context"
	"database/sql"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	agentsvc "github.com/dragodui/my-deploy/internal/agentSvc"
	shareddb "github.com/dragodui/my-deploy/internal/shared/db"
	sharedhttp "github.com/dragodui/my-deploy/internal/shared/http"
	agentpb "github.com/dragodui/my-deploy/internal/shared/proto/agentpb/proto"
	_ "github.com/lib/pq"
	"google.golang.org/grpc"
)

func main() {
	// config
	cfg := agentsvc.NewConfig()

	// db init
	db, err := sql.Open("postgres", cfg.DBDsn)
	if err != nil {
		log.Fatalf("failed to open db: %v", err)
	}
	if err := db.Ping(); err != nil {
		log.Fatalf("failed to ping db: %v", err)
	}
	log.Println("connected to postgres")

	// auto-migration
	migrationDir := "/migrations"
	if _, err := os.Stat(migrationDir); os.IsNotExist(err) {
		migrationDir = "migrations/agent"
	}
	if err := shareddb.Migrate(db, migrationDir); err != nil {
		log.Fatalf("migrations failed: %v", err)
	}

	// repo, service, handler
	agentRepo := agentsvc.NewAgentRepository(db)
	svc := agentsvc.NewAgentService(agentRepo)
	handler := agentsvc.NewAgentHandler(svc)
	registry := agentsvc.NewAgentRegistry()
	wsHandler := agentsvc.NewWSHandler(registry, agentRepo)

	// remove old bootstrap tokens now and then
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if n, err := agentRepo.DeleteStaleBootstrapTokens(ctx); err != nil {
				log.Printf("[WARN] bootstrap token cleanup: %v", err)
			} else if n > 0 {
				log.Printf("removed %d stale bootstrap tokens", n)
			}
			cancel()
			<-ticker.C
		}
	}()

	// grpc for communication between services
	lis, err := net.Listen("tcp", ":"+strconv.Itoa(cfg.GRPCPort))
	if err != nil {
		log.Fatalf("failed to listen for grpc: %v", err)
	}
	grpcServer := grpc.NewServer()
	agentpb.RegisterAgentInternalServer(grpcServer, &agentsvc.AgentGRPCServer{Registry: registry, Repo: agentRepo})
	go func() {
		if err := grpcServer.Serve(lis); err != nil {
			log.Fatalf("grpc server stopped: %v", err)
		}
	}()

	// http for gateway
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /api/agent", handler.RegisterOrGet)
	mux.HandleFunc("GET /api/agents", handler.ListByUser)
	mux.HandleFunc("POST /api/agent/bootstrap", handler.CreateBootstrapToken)
	mux.HandleFunc("POST /api/agent/bootstrap/exchange", handler.ExchangeBootstrapToken)
	mux.HandleFunc("GET /ws/agent", wsHandler.HandleAgentWS)

	log.Printf("Starting HTTP server on port %d...", cfg.Port)
	if err := sharedhttp.NewServer(":"+strconv.Itoa(cfg.Port), mux).ListenAndServe(); err != nil {
		log.Fatalf("failed to start http server: %v", err)
	}
}
