package main

import (
	"flag"
	"fmt"
	"os"

	"hitall.com/middle-platform/analytics-service/internal/app"
)

func main() {
	configPath := flag.String("config", "configs/config.yaml", "YAML 配置文件路径")
	flag.Parse()
	if err := app.Run(*configPath); err != nil {
		fmt.Fprintf(os.Stderr, "analytics-service 启动失败: %v\n", err)
		os.Exit(1)
	}
}
