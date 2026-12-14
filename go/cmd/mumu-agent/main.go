package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"image/jpeg"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"mumu-cloud/internal/collector"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	config := flag.String("config", "agent.json", "采集端配置")
	discover := flag.Bool("discover", false, "查看实例清单")
	check := flag.String("check", "", "对指定实例试截一帧")
	output := flag.String("output", "", "保存试截图的 JPEG 路径")
	background := flag.Bool("background", false, "后台运行并写入日志")
	version := flag.Bool("version", false, "打印 Agent 版本")
	flag.Parse()
	if *version {
		fmt.Println(collector.Version)
		return nil
	}
	if *discover && *check != "" || *output != "" && *check == "" {
		return fmt.Errorf("请分别使用 --discover 或 --check，--output 需要 --check")
	}
	if *background {
		if *discover || *check != "" {
			return fmt.Errorf("--background 只能用于持续运行")
		}
		hideConsole()
		if err := openBackgroundLog(*config); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(*config)
	if err != nil {
		return err
	}
	var cfg collector.Config
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &cfg); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	var source interface {
		collector.Source
		Start(context.Context) error
		Close()
	}
	if cfg.Mode == "local_mumu" {
		mumu, err := collector.NewMuMu(cfg)
		if err != nil {
			return err
		}
		if *discover {
			inventory, err := mumu.Inventory(ctx)
			if err != nil {
				return err
			}
			return out.Encode(inventory)
		}
		if len(cfg.LocalInstances) == 0 && !cfg.AutoDiscover && len(cfg.Templates) == 0 && !cfg.MonitorHost && !cfg.HostPower {
			return fmt.Errorf("请先运行 --discover，再通过 local_instances 绑定实例")
		}
		if *output != "" {
			return fmt.Errorf("local_mumu 的 --check 检查视频连接")
		}
		source = mumu
	} else {
		adb, err := collector.NewADB(cfg)
		if err != nil {
			return err
		}
		source = adb
	}
	if err := source.Start(ctx); err != nil {
		return err
	}
	defer source.Close()
	if *discover || *check != "" {
		visible, err := source.Discover(ctx)
		if err != nil {
			return err
		}
		if *discover {
			return out.Encode(visible)
		}
		var chosen *collector.Device
		for i := range visible {
			if visible[i].Index == *check {
				if chosen != nil {
					return fmt.Errorf("实例编号 %s 映射有歧义", *check)
				}
				chosen = &visible[i]
			}
		}
		if chosen == nil || chosen.State != "ready" {
			return fmt.Errorf("实例 %s 尚不可预览，请核对 ADB 状态", *check)
		}
		start := time.Now()
		if mumu, ok := source.(*collector.MuMu); ok {
			if err := mumu.CheckVideo(ctx, *chosen); err != nil {
				return err
			}
			return out.Encode(map[string]any{"index": chosen.Index, "codec": "h264", "elapsed_ms": time.Since(start).Milliseconds()})
		}
		data, err := source.Screenshot(ctx, *chosen)
		if err != nil {
			return err
		}
		capture, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			return err
		}
		result := map[string]any{"index": chosen.Index, "name": chosen.Name, "serial": chosen.Serial,
			"width": capture.Width, "height": capture.Height, "bytes": len(data), "elapsed_ms": time.Since(start).Milliseconds()}
		if *output != "" {
			file, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, writeErr := file.Write(data)
			closeErr := file.Close()
			if writeErr != nil || closeErr != nil {
				_ = os.Remove(*output)
				if writeErr != nil {
					return writeErr
				}
				return closeErr
			}
			result["output"] = *output
		}
		return out.Encode(result)
	}
	runner, err := collector.NewRunner(cfg, source)
	if err != nil {
		return err
	}
	return runner.Run(ctx)
}

func openBackgroundLog(config string) error {
	dir := filepath.Join(filepath.Dir(config), "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "agent.stderr.log")
	if err := os.Rename(path, path+".previous"); err != nil && !os.IsNotExist(err) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	os.Stderr = file
	slog.SetDefault(slog.New(slog.NewTextHandler(file, nil)))
	return nil
}
