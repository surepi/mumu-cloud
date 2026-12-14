package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
)

type target struct {
	system string
	pkg    string
	binary string
}

var server = target{system: "linux", pkg: "./cmd/mumu-cloud", binary: "mumu-cloud-linux-amd64"}
var agent = target{system: "windows", pkg: "./cmd/mumu-agent", binary: "mumu-agent-windows-amd64.exe"}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("mumu-build", flag.ContinueOnError)
	output := flags.String("out", filepath.Join("bin", "build"), "编译产物目录")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "用法: go run ./cmd/mumu-build [-out 目录] [all|server|agent]")
		fmt.Fprintln(flags.Output(), "默认编译 Linux amd64 主程序和 Windows amd64 Agent。")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 1 {
		return fmt.Errorf("只接受一个编译目标，请用 -h 查看用法")
	}

	var targets []target
	switch flags.Arg(0) {
	case "", "all":
		targets = []target{server, agent}
	case "server":
		targets = []target{server}
	case "agent":
		targets = []target{agent}
	default:
		return fmt.Errorf("未知的编译目标 %q，请选择 all、server 或 agent", flags.Arg(0))
	}
	if *output == "" {
		return fmt.Errorf("编译产物目录不能为空")
	}
	goBinary, err := exec.LookPath("go")
	if root := runtime.GOROOT(); err != nil && root != "" {
		name := "go"
		if runtime.GOOS == "windows" {
			name = "go.exe"
		}
		goBinary, err = exec.LookPath(filepath.Join(root, "bin", name))
	}
	if err != nil {
		return fmt.Errorf("无法找到 Go 工具链: %w", err)
	}
	dir, err := filepath.Abs(*output)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(dir, ".mumu-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)

	for _, job := range targets {
		fmt.Fprintf(os.Stderr, "正在编译 %s\n", job.binary)
		cmd := exec.CommandContext(ctx, goBinary, "build", "-buildvcs=false", "-trimpath", "-o", filepath.Join(staging, job.binary), job.pkg)
		cmd.Env = append(os.Environ(), "GOOS="+job.system, "GOARCH=amd64", "CGO_ENABLED=0")
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("编译 %s 失败: %w", job.binary, err)
		}
	}
	for _, job := range targets {
		path := filepath.Join(dir, job.binary)
		if err := os.Rename(filepath.Join(staging, job.binary), path); err != nil {
			return fmt.Errorf("保存 %s 失败: %w", path, err)
		}
		fmt.Println(path)
	}
	return nil
}
