package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/application"
	"github.com/kmradished/GOsapiens/internal/discoveryhttp"
	"github.com/kmradished/GOsapiens/internal/lifecycle"
	"github.com/kmradished/GOsapiens/internal/likehttp"
	"github.com/kmradished/GOsapiens/internal/likes"
	"github.com/kmradished/GOsapiens/internal/postgres"
	"github.com/kmradished/GOsapiens/internal/profileapi"
	"github.com/kmradished/GOsapiens/internal/profilehttp"
	"github.com/kmradished/GOsapiens/internal/rankingclient"
	"github.com/kmradished/GOsapiens/internal/webserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	if err := run(logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) (err error) {
	cfg, err := webserver.LoadConfig()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	resources, err := assemble(stop, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, resources.cleanup.Close()) }()
	ready := webserver.NewReadiness(cfg.ReadyTTL, cfg.RecoveryThreshold)
	admission, err := webserver.NewAdmission(cfg.MaxActiveRequests, cfg.MaxQueuedRequests)
	if err != nil {
		return err
	}
	work, cancelWork := context.WithCancel(context.Background())
	defer cancelWork()
	monitor, stopMonitor := context.WithCancel(context.Background())
	defer stopMonitor()
	monitorDone := make(chan struct{})
	go func() {
		defer close(monitorDone)
		ready.Monitor(monitor, cfg.ProbeInterval, cfg.ProbeTimeout,
			func(ctx context.Context) (error, error) {
				databaseErr := postgres.CheckReady(ctx, resources.pool)
				rpc, cancel := context.WithTimeout(ctx, cfg.RankingTimeout)
				defer cancel()
				_, rankingErr := resources.ranking.Rank(rpc, &rankingv1.RankRequest{})
				return databaseErr, rankingErr
			}, logger)
	}()
	handler := newHandler(cfg, logger, resources.profiles, postgres.New(resources.pool), resources.recommendationRank, ready, admission)
	server := webserver.NewHTTPServer(cfg, handler)
	server.BaseContext = func(net.Listener) context.Context { return work }
	logger.Info("server started", "address", resources.listener.Addr().String())
	return webserver.RunManaged(stop, server, resources.listener, cfg.ShutdownTimeout, webserver.Shutdown{
		Logger: logger, Admission: admission, Readiness: ready, CancelRequests: cancelWork,
		StopMonitor: stopMonitor, MonitorDone: monitorDone,
	})
}

type resources struct {
	pool               *pgxpool.Pool
	ranking            rankingv1.RankingServiceClient
	recommendationRank *rankingclient.Client
	profiles           *profileapi.Client
	listener           net.Listener
	cleanup            lifecycle.Cleanup
}

func assemble(ctx context.Context, cfg webserver.Config) (_ *resources, err error) {
	r := &resources{}
	defer func() {
		if err != nil {
			err = errors.Join(err, r.cleanup.Close())
		}
	}()
	httpClient := webserver.NewHTTPClient(cfg)
	r.cleanup.Add(func() error { httpClient.CloseIdleConnections(); return nil })
	r.profiles, err = profileapi.NewClient(cfg.ProfileURL, httpClient, cfg.ProfileMaxBytes)
	if err != nil {
		return nil, fmt.Errorf("profile client: %w", err)
	}
	connect, cancel := context.WithTimeout(ctx, cfg.StartupTimeout)
	r.pool, err = postgres.OpenWithMaxConns(connect, os.Getenv("DATABASE_URL"), int32(cfg.DBMaxConns))
	cancel()
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	r.cleanup.Add(func() error { r.pool.Close(); return nil })
	conn, err := grpc.NewClient(cfg.RankingAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("ranking client: %w", err)
	}
	r.cleanup.Add(conn.Close)
	r.ranking = rankingv1.NewRankingServiceClient(conn)
	r.recommendationRank, err = rankingclient.NewWithService(r.ranking, cfg.RankingTimeout)
	if err != nil {
		return nil, fmt.Errorf("ranking client: %w", err)
	}
	r.listener, err = net.Listen("tcp", cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("listen: %w", err)
	}
	r.cleanup.Add(func() error {
		err := r.listener.Close()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		return err
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r, nil
}

func newHandler(cfg webserver.Config, logger *slog.Logger, profiles likes.ProfileSource,
	store *postgres.Store, rank *rankingclient.Client, ready *webserver.Readiness, admission *webserver.Admission,
) http.Handler {
	// HTTP-проверка до транзакции, повторная проверка профилей и блокировок в Store.Like
	checker := likes.NewService(profiles, nil)
	like := application.NewServiceWithLikeStore(checker.Check, store)
	discovery := application.NewDiscoveryServiceWithStore(store, nil)
	recommendations := application.NewRecommendationService(store, rank.Rank, cfg.RecommendationWorkers)

	putLike := likehttp.NewPutLikeHandler(
		like.LikeContext, webserver.CurrentUser, webserver.ValidID,
		func(err error) bool { return errors.Is(err, profileapi.ErrDependency) },
	)
	getPair := likehttp.NewGetPairHandlerContext(like.PairMatchedContext, webserver.CurrentUser, webserver.ValidID)
	deleteLike := likehttp.NewDeleteLikeHandler(store.Unlike, webserver.CurrentUser, webserver.ValidID)
	putBlock := likehttp.NewPutBlockHandler(store.Block, webserver.CurrentUser, webserver.ValidID)
	getDiscovery := discoveryhttp.NewGetDiscoveryContextHandler(discovery.DiscoverContext, webserver.CurrentUser)
	getRecommendations := discoveryhttp.NewGetRecommendationsHandler(recommendations.Recommend, webserver.CurrentUser, logger)
	profile := profilehttp.NewHandler(store, webserver.CurrentUser, webserver.ValidID)

	return webserver.NewManagedHandler(cfg, logger, map[string]http.Handler{
		"PUT /v1/me/likes/{targetID}":    putLike,
		"DELETE /v1/me/likes/{targetID}": deleteLike,
		"GET /v1/me/pairs/{targetID}":    getPair,
		"PUT /v1/me/blocks/{targetID}":   putBlock,
		"GET /v1/me/discovery":           getDiscovery,
		"GET /v1/me/recommendations":     getRecommendations,
		"GET /v1/profiles/{profileID}":   profile,
		"PUT /v1/profiles/{profileID}":   profile,
	}, ready, admission)
}
