package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	hostTTL       = 20 * time.Second
	previewTTL    = 20 * time.Second
	assignmentTTL = 10 * time.Second
	frameTTL      = 15 * time.Second
	sessionTTL    = 12 * time.Hour
	maxFrameBytes = 512 * 1024
	maxSyncBytes  = 1024 * 1024
	cookieName    = "mumu_session"
)

var localID = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
var runIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{32,100}$`)

type Server struct {
	db            *pgxpool.Pool
	mu            sync.Mutex
	run           runtimeState
	secureCookies bool
	dummyHash     string
	hashSlots     chan struct{}
	loginMu       sync.Mutex
	attempts      map[string][]time.Time
	wakeTargets   map[string]wakeTarget
	agentReleases string
	agentUpdates  map[string]agentUpdate
}

type apiError struct {
	code    int
	message string
}

func (e apiError) Error() string { return e.message }

func fail(code int, message string) error {
	if message == "" {
		message = http.StatusText(code)
	}
	return apiError{code, message}
}

type endpoint func(http.ResponseWriter, *http.Request) error

func New(db *pgxpool.Pool, secureCookies bool) *Server {
	return &Server{
		db: db, run: newRuntime(), secureCookies: secureCookies,
		dummyHash: HashPassword(token()), hashSlots: make(chan struct{}, 3),
		attempts:     make(map[string][]time.Time),
		agentUpdates: make(map[string]agentUpdate),
	}
}

func (s *Server) Handler(webRoot string) (http.Handler, error) {
	if _, err := os.Stat(filepath.Join(webRoot, "index.html")); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(webRoot, "index.html"))
	})
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServer(http.Dir(webRoot))))
	mux.HandleFunc("GET /api/v1/previews/{preview}/video", respond(s.getVideo))
	mux.HandleFunc("GET /agent/v1/instances/{instance}/video", respond(s.uploadVideo))
	for route, handler := range map[string]endpoint{
		"PUT /api/v1/admin/hosts/{host}/recycle":                    s.setRecycleTemplate,
		"GET /api/v1/shop":                                          s.shop,
		"POST /api/v1/admin/plans":                                  s.createPlan,
		"PUT /api/v1/admin/plans/{plan}":                            s.enablePlan,
		"POST /api/v1/orders":                                       s.placeOrder,
		"POST /api/v1/orders/{order}/cancel":                        s.cancelOrder,
		"POST /api/v1/admin/orders/{order}/confirm":                 s.confirmOrder,
		"POST /api/v1/login":                                        s.login,
		"GET /api/v1/session":                                       s.session,
		"POST /api/v1/logout":                                       s.logout,
		"PUT /api/v1/account/password":                              s.changePassword,
		"PUT /api/v1/admin/users/{user}/password":                   s.changePassword,
		"GET /api/v1/account/sessions":                              s.listSessions,
		"DELETE /api/v1/account/sessions/{session}":                 s.revokeSessions,
		"GET /api/v1/admin/users/{user}/sessions":                   s.listSessions,
		"DELETE /api/v1/admin/users/{user}/sessions/{session}":      s.revokeSessions,
		"GET /api/v1/admin/hosts/{host}/operations":                 s.agentOperations,
		"PUT /api/v1/admin/hosts/{host}/settings":                   s.setAgentSettings,
		"GET /api/v1/admin/alerts":                                  s.listAlerts,
		"GET /api/v1/admin/audit":                                   s.listAudit,
		"GET /api/v1/instances":                                     s.listInstances,
		"GET /api/v1/instances/{instance}":                          s.getInstance,
		"POST /api/v1/instances/{instance}/previews":                s.openPreview,
		"PUT /api/v1/previews/{preview}":                            s.renewPreview,
		"DELETE /api/v1/previews/{preview}":                         s.closePreview,
		"POST /api/v1/previews/{preview}/clipboard":                 s.previewClipboard,
		"POST /api/v1/previews/{preview}/input":                     s.previewInput,
		"GET /api/v1/previews/{preview}/frame":                      s.getFrame,
		"POST /agent/v1/sync":                                       s.syncAgent,
		"POST /api/v1/admin/hosts/{host}/check-update":              s.requestAgentCheck,
		"GET /agent/v1/updates/release":                             s.agentRelease,
		"GET /agent/v1/updates/binary/{version}":                    s.agentReleaseBinary,
		"GET /agent/v1/updates/status":                              s.agentUpdateStatus,
		"POST /agent/v1/updates/claim":                              s.claimAgentUpdate,
		"DELETE /agent/v1/updates/claim/{claim}":                    s.finishAgentUpdate,
		"POST /agent/v1/power/claim":                                s.claimPower,
		"PUT /agent/v1/power/{task}":                                s.finishPower,
		"POST /agent/v1/host-jobs/claim":                            s.claimHostJob,
		"PUT /agent/v1/host-jobs/{job}":                             s.finishHostJob,
		"PUT /agent/v1/instances/{instance}/frame":                  s.uploadFrame,
		"GET /api/v1/admin/rental-pool":                             s.listPool,
		"POST /api/v1/admin/rental-pool/{instance}/enroll":          s.enrollDevice,
		"POST /api/v1/admin/rental-pool/{instance}/confirm-cleanup": s.confirmCleanup,
		"POST /api/v1/admin/rentals/{rental}/transfer":              s.transferRental,
		"POST /api/v1/admin/rentals/{rental}/compensate":            s.compensateRental,
		"PUT /api/v1/admin/instances/{instance}/maintenance":        s.setMaintenance,
		"POST /api/v1/admin/rentals":                                s.issueRental,
		"GET /api/v1/admin/instances/{instance}/power/{task}":       s.getPowerTask,
		"POST /api/v1/admin/instances/{instance}/power":             s.queuePower,
		"POST /api/v1/instances/{instance}/power":                   s.queuePower,
		"PUT /api/v1/admin/rentals/{rental}/ends-at":                s.updateRentalDeadline,
		"GET /api/v1/rentals":                                       s.listRentals,
		"POST /api/v1/rentals/{rental}/return":                      s.returnRental,
		"GET /api/v1/admin/hosts":                                   s.listHosts,
		"POST /api/v1/admin/hosts":                                  s.createHost,
		"PUT /api/v1/admin/hosts/{host}/auto-pool":                  s.setHostAutoPool,
		"POST /api/v1/admin/hosts/{host}/jobs":                      s.queueHostJob,
		"POST /api/v1/admin/hosts/{host}/wake":                      s.wakeHost,
		"POST /api/v1/admin/hosts/{host}/rotate":                    s.rotateHost,
		"DELETE /api/v1/admin/hosts/{host}/token":                   s.revokeHost,
		"GET /api/v1/admin/users":                                   s.listUsers,
		"GET /api/v1/admin/tenants":                                 s.tenantDirectory,
		"PUT /api/v1/admin/tenants/{tenant}":                        s.editTenant,
		"DELETE /api/v1/admin/tenants/{tenant}":                     s.archiveTenant,
		"POST /api/v1/admin/tenants/{tenant}/restore":               s.archiveTenant,
		"GET /api/v1/admin/tenants/{tenant}":                        s.tenantDetail,
		"POST /api/v1/admin/users":                                  s.createUser,
		"PUT /api/v1/admin/users/{user}/control":                    s.setTenantControl,
		"PUT /api/v1/admin/users/{user}/enabled":                    s.enableUser,
	} {
		mux.HandleFunc(route, wrap(handler))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if len(r.URL.Path) < 8 || r.URL.Path[:8] != "/assets/" {
			w.Header().Set("Cache-Control", "private, no-store")
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func wrap(handler endpoint) http.HandlerFunc {
	handle := respond(handler)
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		handle(w, r.WithContext(ctx))
	}
}

func respond(handler endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := handler(w, r); err != nil {
			var e apiError
			if !errors.As(err, &e) {
				slog.Error("request failed", "path", r.URL.Path, "error", err)
				e = apiError{500, "服务暂时不可用"}
			}
			writeJSON(w, e.code, map[string]string{"detail": e.message})
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func body(w http.ResponseWriter, r *http.Request, maximum int64) ([]byte, error) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maximum))
	if err == nil {
		return data, nil
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return nil, fail(413, "请求体过大")
	}
	return nil, fail(400, "请求已中断")
}

func readJSON(w http.ResponseWriter, r *http.Request, maximum int64, value any) error {
	if contentType(r) != "application/json" {
		return fail(415, "需要 JSON")
	}
	data, err := body(w, r, maximum)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fail(422, "请求内容无效")
	}
	return nil
}

func contentType(r *http.Request) string {
	value, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return value
}

func (s *Server) Sweep(ctx context.Context) {
	go s.monitorAlerts(ctx)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			s.run.prune(now)
			s.mu.Unlock()
			sweepCtx, done := context.WithTimeout(ctx, 3*time.Second)
			err := s.expireRentals(sweepCtx)
			done()
			if err != nil && ctx.Err() == nil {
				slog.Warn("租约到期处理暂时失败", "error", err)
			}
			powerCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err = s.expirePowerTasks(powerCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("电源任务超时处理失败", "error", err)
			}
			hostCtx, hostCancel := context.WithTimeout(ctx, 3*time.Second)
			err = s.expireHostJobs(hostCtx)
			if err == nil {
				err = s.queueRebuilds(hostCtx)
			}
			hostCancel()
			if err != nil && ctx.Err() == nil {
				slog.Warn("主机任务或到期重建处理失败", "error", err)
			}
		}
	}
}

func short(value string, max int) bool {
	return value != "" && utf8.RuneCountInString(value) <= max
}

func id() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic(fmt.Errorf("读取随机源: %w", err))
	}
	return hex.EncodeToString(bytes[:])
}

func token() string {
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic(fmt.Errorf("读取随机源: %w", err))
	}
	return base64.RawURLEncoding.EncodeToString(bytes[:])
}

func digest(value string) string {
	result := sha256.Sum256([]byte(value))
	return hex.EncodeToString(result[:])
}

func epoch(value *time.Time) *float64 {
	if value == nil {
		return nil
	}
	seconds := float64(value.Unix()) + float64(value.Nanosecond())/1e9
	return &seconds
}
