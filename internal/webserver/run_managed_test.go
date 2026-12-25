package webserver

import (
	"context"
	"errors"
	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/lifecycle"
	"github.com/kmradished/GOsapiens/internal/rankingtest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

func waitClosed(t *testing.T, ch <-chan struct{}, name string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("waiting for %s", name)
	}
}

func TestManagedShutdownWaitsForRPCHandlersAndMonitor(t *testing.T) {
	for _, forced := range []bool{false, true} {
		name := "graceful"
		if forced {
			name = "forced"
		}
		t.Run(name, func(t *testing.T) {
			dependency := rankingtest.NewBlockingServer()
			rpcListener := bufconn.Listen(1 << 20)
			rpcServer := grpc.NewServer()
			rankingv1.RegisterRankingServiceServer(rpcServer, dependency)
			rpcStopped := make(chan error, 1)
			go func() { rpcStopped <- rpcServer.Serve(rpcListener) }()
			t.Cleanup(func() { rpcServer.Stop(); _ = rpcListener.Close(); <-rpcStopped })
			conn, err := grpc.NewClient("passthrough:///ranking", grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return rpcListener.DialContext(ctx) }))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			client := rankingv1.NewRankingServiceClient(conn)
			ready := NewReadiness(time.Minute, 1)
			ready.Observe(time.Now(), nil, nil)
			admission, err := NewAdmission(1, 1)
			if err != nil {
				t.Fatal(err)
			}
			requests, cancelRequests := context.WithCancel(context.Background())
			t.Cleanup(cancelRequests)
			monitor, stopMonitor := context.WithCancel(context.Background())
			t.Cleanup(stopMonitor)
			monitorDone := make(chan struct{})
			allowMonitorExit := make(chan struct{})
			allowHandlerExit := make(chan struct{})
			var monitorOnce, handlerOnce sync.Once
			releaseMonitor := func() { monitorOnce.Do(func() { close(allowMonitorExit) }) }
			releaseHandler := func() { handlerOnce.Do(func() { close(allowHandlerExit) }) }
			t.Cleanup(releaseMonitor)
			t.Cleanup(releaseHandler)
			go func() {
				defer close(monitorDone)
				ready.Monitor(monitor, time.Hour, time.Hour, func(probe context.Context) (error, error) {
					<-probe.Done()
					return probe.Err(), probe.Err()
				}, slog.New(slog.NewTextHandler(io.Discard, nil)))
				<-allowMonitorExit
			}()
			handlerExited := make(chan struct{})
			rpcFinished := make(chan error, 1)
			handler := admission.Wrap(ready, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(handlerExited)
				_, err := client.Rank(r.Context(), &rankingv1.RankRequest{})
				rpcFinished <- err
				<-allowHandlerExit
				w.WriteHeader(http.StatusNoContent)
			}))
			server := &http.Server{Handler: handler, BaseContext: func(net.Listener) context.Context { return requests }}
			t.Cleanup(func() { _ = server.Close() })
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			stop, signalStop := context.WithCancel(context.Background())
			t.Cleanup(signalStop)
			grace := 5 * time.Second
			if forced {
				grace = 0
			}
			var cleanup lifecycle.Cleanup
			poolClosedAfterWorkers := false
			cleanup.Add(func() error {
				select {
				case <-handlerExited:
				default:
					return errors.New("pool closed before handler")
				}
				select {
				case <-monitorDone:
				default:
					return errors.New("pool closed before monitor")
				}
				if conn.GetState() != connectivity.Shutdown {
					return errors.New("pool closed before RPC client")
				}
				poolClosedAfterWorkers = true
				return nil
			})
			cleanup.Add(conn.Close)
			result := make(chan error, 1)
			go func() {
				err := RunManaged(stop, server, listener, grace, Shutdown{Admission: admission, Readiness: ready,
					CancelRequests: cancelRequests, StopMonitor: stopMonitor, MonitorDone: monitorDone})
				result <- errors.Join(err, cleanup.Close())
			}()
			httpClient := &http.Client{Timeout: 8 * time.Second}
			t.Cleanup(httpClient.CloseIdleConnections)
			call := func() <-chan int {
				done := make(chan int, 1)
				go func() {
					response, err := httpClient.Get("http://" + listener.Addr().String())
					if err != nil {
						done <- 0
						return
					}
					_ = response.Body.Close()
					done <- response.StatusCode
				}()
				return done
			}
			first := call()
			waitClosed(t, dependency.Started(), "active RPC")
			second := call()
			waitCounts(t, admission, 1, 1)
			signalStop()
			waitClosed(t, admission.Draining(), "drain")
			if _, err := admission.Acquire(context.Background()); !errors.Is(err, ErrDraining) {
				t.Fatal(err)
			}
			select {
			case status := <-second:
				if status != 503 && !(forced && status == 0) {
					t.Fatalf("queued request status=%d", status)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("queued request did not leave")
			}
			if forced {
				waitClosed(t, dependency.Canceled(), "forced RPC cancellation")
			} else {
				if requests.Err() != nil {
					t.Fatal("graceful shutdown canceled accepted work")
				}
				dependency.Release()
			}
			select {
			case err := <-rpcFinished:
				if !forced && err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("RPC did not finish")
			}
			select {
			case err := <-result:
				t.Fatalf("returned before handler exit: %v", err)
			default:
			}
			if conn.GetState() == connectivity.Shutdown {
				t.Fatal("RPC client closed before handler")
			}
			releaseHandler()
			waitClosed(t, handlerExited, "handler completion")
			select {
			case err := <-result:
				t.Fatalf("returned before monitor exit: %v", err)
			default:
			}
			releaseMonitor()
			select {
			case err := <-result:
				if forced && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("forced result=%v", err)
				}
				if !forced && err != nil {
					t.Fatal(err)
				}
				if !poolClosedAfterWorkers {
					t.Fatal("dependencies closed before workers")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("main did not finish")
			}
			select {
			case status := <-first:
				if !forced && status != 204 {
					t.Fatalf("active request status=%d", status)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP request did not finish")
			}
			waitCounts(t, admission, 0, 0)
		})
	}
}
