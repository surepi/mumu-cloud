package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"mumu-cloud/internal/platform"
	"mumu-cloud/internal/store"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) < 2 {
		return fmt.Errorf("用法: mumu-cloud serve | migrate | import-snapshot | create-admin")
	}
	command := os.Args[1]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	listen := flags.String("listen", "127.0.0.1:8001", "HTTP 监听地址")
	web := flags.String("web-root", "mumu_cloud/static", "现有看板静态目录")
	localHTTP := flags.Bool("insecure-local", false, "仅在回环地址允许普通 HTTP 会话")
	source := flags.String("snapshot", "", "SQLite 导出的快照文件路径")
	username := flags.String("username", "", "管理员账号")
	passwordFile := flags.String("password-file", "", "权限受限的密码文件")
	if err := flags.Parse(os.Args[2:]); err != nil {
		return err
	}
	switch command {
	case "serve", "migrate", "import-snapshot", "create-admin":
	default:
		return fmt.Errorf("未知命令 %s", command)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	db, err := store.Open(ctx, os.Getenv("MUMU_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := store.Migrate(ctx, db); err != nil {
		return err
	}
	switch command {
	case "migrate":
		log.Println("PostgreSQL schema 已就绪")
	case "import-snapshot":
		if *source == "" {
			return fmt.Errorf("请指定 --snapshot")
		}
		fd, err := os.Open(*source)
		if err != nil {
			return err
		}
		defer fd.Close()
		result, err := store.Import(ctx, db, fd)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(result)
	case "create-admin":
		if *username == "" || *passwordFile == "" {
			return fmt.Errorf("请指定 --username 和 --password-file")
		}
		password, err := os.ReadFile(*passwordFile)
		if err != nil {
			return err
		}
		return platform.CreateAdmin(ctx, db, *username, strings.TrimRight(string(password), "\r\n"))
	case "serve":
		host, _, err := net.SplitHostPort(*listen)
		if err != nil {
			return err
		}
		if *localHTTP && (net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback()) {
			return fmt.Errorf("--insecure-local 仅支持回环地址")
		}
		app := platform.New(db, !*localHTTP)
		if err := app.ConfigureAgentReleases(os.Getenv("MUMU_AGENT_RELEASE_DIR")); err != nil {
			return err
		}
		if err := app.ConfigureWake(os.Getenv("MUMU_WAKE_TARGETS")); err != nil {
			return err
		}
		handler, err := app.Handler(*web)
		if err != nil {
			return err
		}
		go app.Sweep(ctx)
		server := &http.Server{
			Addr: *listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
			MaxHeaderBytes: 16 * 1024,
		}
		go func() {
			<-ctx.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			_ = server.Shutdown(ctx)
		}()
		log.Printf("MuMu HTTP 已监听 %s", *listen)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	return nil
}
