// atrium-agent runs the private proactive control plane beside Atrium Core.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/DituLin/Atrium/internal/agentcore"
	"github.com/DituLin/Atrium/internal/agentruntime"
	"github.com/DituLin/Atrium/internal/agentserver"
	"gopkg.in/natefinch/lumberjack.v2"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "atrium-agent:", err)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: atrium-agent init|serve --config /absolute/config.json [--data-dir /absolute/state]")
	}
	fs := flag.NewFlagSet("atrium-agent", flag.ContinueOnError)
	config := fs.String("config", "", "private configuration path")
	data := fs.String("data-dir", "", "private state directory (init only)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *config == "" || !filepath.IsAbs(*config) {
		return errors.New("absolute --config is required")
	}
	switch args[0] {
	case "init":
		return initialize(*data, *config)
	case "serve":
		return serve(*config)
	default:
		return errors.New("unknown command")
	}
}
func initialize(dir, path string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("absolute --data-dir is required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("cannot create private directory")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return errors.New("data directory must be non-symlink mode 0700")
	}
	c := agentruntime.Config{DataDir: dir}
	if err = c.Validate(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("configuration exists or is not writable")
	}
	_, err = f.Write(append(b, '\n'))
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	_, err = readToken(dir)
	return err
}
func readToken(dir string) (string, error) {
	path := filepath.Join(dir, "dashboard.token")
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, err = f.WriteString(hex.EncodeToString(b))
		ce := f.Close()
		if err == nil {
			err = ce
		}
	}
	if err != nil && !errors.Is(err, os.ErrExist) {
		return "", errors.New("cannot create dashboard token")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return "", errors.New("dashboard token must be private regular file")
	}
	b, err = os.ReadFile(path)
	if err != nil || len(b) != 64 {
		return "", errors.New("invalid dashboard token")
	}
	if _, err = hex.DecodeString(string(b)); err != nil {
		return "", errors.New("invalid dashboard token")
	}
	return string(b), nil
}
func validateListen(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return errors.New("invalid listen address")
	}
	ip := net.ParseIP(host)
	n, err := strconv.Atoi(port)
	if ip == nil || !ip.IsLoopback() || err != nil || n < 1 || n > 65535 {
		return errors.New("listen must be numeric loopback with port 1..65535")
	}
	return nil
}
func serve(path string) error {
	cfg, err := agentruntime.LoadConfig(path)
	if err != nil {
		return err
	}
	if err = validateListen(cfg.Listen); err != nil {
		return err
	}
	if err = os.MkdirAll(cfg.DataDir, 0700); err != nil {
		return errors.New("cannot create state directory")
	}
	token, err := readToken(cfg.DataDir)
	if err != nil {
		return err
	}
	store, err := agentcore.Open(filepath.Join(cfg.DataDir, "agent.db"), agentcore.Options{Capabilities: cfg.Capabilities(), MaxRunsPerHour: cfg.MaxTasksPerHour})
	if err != nil {
		return err
	}
	defer store.Close()
	logDir := filepath.Join(cfg.DataDir, "logs")
	if err = os.MkdirAll(logDir, 0700); err != nil {
		return errors.New("cannot create log directory")
	}
	logInfo, err := os.Lstat(logDir)
	if err != nil || !logInfo.IsDir() || logInfo.Mode().Perm() != 0700 {
		return errors.New("log directory must be private")
	}
	logWriter := &lumberjack.Logger{Filename: filepath.Join(logDir, "agent.log"), MaxSize: 10, MaxBackups: 3, MaxAge: 7, Compress: true}
	defer logWriter.Close()
	logger := slog.New(slog.NewJSONHandler(logWriter, nil))
	slog.SetDefault(logger)
	engine := &agentruntime.Engine{Store: store, Tools: &agentruntime.Tools{Config: cfg}, Logger: logger}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err = engine.InitializeProjects(ctx); err != nil {
		return errors.New("project initialization failed")
	}
	handler := agentserver.New(store, token, cfg.ArtifactDir, agentserver.WithRunnerEnvironment(engine.Tools.RunnerEnvironment))
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return errors.New("agent listen failed")
	}
	defer listener.Close()
	server := localAgentHTTPServer(handler, cfg.Listen)
	var projectServer *http.Server
	var projectListener net.Listener
	if len(cfg.ProjectSources) > 0 {
		peer, peerErr := cfg.ReadProjectCompanion()
		if peerErr != nil || peer.Token == token {
			return errors.New("project companion requires a distinct scoped credential")
		}
		projectHandler, handlerErr := agentserver.NewProjectCompanionHandler(http.NotFoundHandler(), store, engine.ProjectBroker, agentserver.ProjectCompanionPeer{CompanionID: peer.CompanionID, ProjectID: peer.ProjectID, Token: peer.Token})
		if handlerErr != nil {
			return errors.New("project companion configuration invalid")
		}
		identity, tlsErr := agentruntime.EnsureProjectTLS(cfg.DataDir)
		if tlsErr != nil {
			return errors.New("project TLS identity invalid; explicit repair and fresh pairing required")
		}
		projectListener, err = net.Listen("tcp", cfg.ProjectListen)
		if err != nil {
			return errors.New("project listen failed")
		}
		defer projectListener.Close()
		projectServer = localAgentHTTPServer(projectHandler, cfg.ProjectListen)
		projectServer.TLSConfig = identity
	}
	finished := make(chan struct{})
	go func() { defer close(finished); engine.Run(ctx) }()
	errs := make(chan error, 2)
	go func() { errs <- server.Serve(listener) }()
	if projectServer != nil {
		go func() { errs <- projectServer.ServeTLS(projectListener, "", "") }()
	}
	logger.Info("agent_started", "listen", cfg.Listen, "workers", cfg.Workers)
	select {
	case <-ctx.Done():
	case err = <-errs:
		cancel()
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer stopCancel()
	_ = server.Shutdown(stopCtx)
	if projectServer != nil {
		_ = projectServer.Shutdown(stopCtx)
	}
	<-finished
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("agent server failed")
	}
	return nil
}

// Each listener has one exact authority; the TLS port exposes only the scoped
// companion protocol, never the general dashboard or operator token.
func localAgentHTTPServer(handler http.Handler, address string) *http.Server {
	return &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, address) {
			http.Error(w, "invalid host", http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	}), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
}
