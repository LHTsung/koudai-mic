// headless 是跨平台的測試用接收端。
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"

	"koudaimic/internal/runner"
)

func main() {
	var o runner.Options
	flag.StringVar(&o.Config, "config", "headless-config.json", "設定檔")
	flag.StringVar(&o.Page, "page", "http://localhost:8080/", "手機頁網址")
	o.Bind(flag.CommandLine)
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := runner.Headless(ctx, o); err != nil {
		log.Fatal(err)
	}
}
