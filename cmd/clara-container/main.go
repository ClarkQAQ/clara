// Command clara-container connects an independent Podkit node to Clara Cloud.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"clara/internal/selected/containers/cloud/node"
	"github.com/samber/do/v2"
)

var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	url := flag.String("url", os.Getenv("CLARA_CLOUD_URL"), "Cloud base URL")
	id := flag.String("id", os.Getenv("CLARA_NODE_ID"), "registered node ID")
	token := flag.String("token", os.Getenv("CLARA_NODE_TOKEN"), "node registration token")
	root := flag.String("data", "container-data", "persistent node directory")
	flag.Parse()
	if *showVersion {
		fmt.Println("Clara Container", version)
		return
	}
	if *id == "" || *url == "" || *token == "" {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	i := do.New()
	node.Register(i, *root)
	w, err := do.Invoke[*node.Worker](i)
	if err != nil {
		log.Fatal(err)
	}
	defer w.Close()
	w.Connect(ctx, *url, *id, *token, func(err error) { log.Printf("%v; reconnecting", err) })
}
