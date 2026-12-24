package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
)

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	if err := run(os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Print(err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(`RuleRelay
  rule-relay client [-config client.json] [-tun]
  rule-relay read-rules -file rules.json
`)
		return nil
	}
	command := args[0]
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	switch command {
	case "client":
		path := flags.String("config", command+".json", "path to the JSON configuration")
		watchParent := flags.Bool("watch-parent", false, "stop when the controlling process closes stdin")
		useTun := flags.Bool("tun", false, "route client traffic automatically through the Windows TUN adapter")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		if *watchParent {
			go func() { io.Copy(io.Discard, os.Stdin); cancel() }()
		}
		config, err := loadClientConfig(*path)
		if err != nil {
			return err
		}
		initial, err := config.initialSync(ctx)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if *useTun {
			return runTun(ctx, config, initial)
		}
		handler, link, err := newClientHandler(config)
		if err != nil {
			return err
		}
		proxy := newLive(handler)
		listener, err := net.Listen("tcp", config.Listen)
		if err != nil {
			return err
		}
		server := newHTTPServer(config.Listen, proxy)
		log.Printf("explicit proxy listening on http://%s (default: %s)", listener.Addr(), config.DefaultAction)
		if link != nil {
			go link.runUpdates(ctx, config, proxy, nil, initial)
		}
		go func() { <-ctx.Done(); server.Close() }()
		err = server.Serve(listener)
		if ctx.Err() != nil {
			return nil
		}
		return err
	case "read-rules":
		path := flags.String("file", "", "path to a RuleRelay JSON rule file")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		if *path == "" {
			return errors.New("read-rules requires -file")
		}
		rules, err := loadRuleImport(*path)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(rules)
	default:
		return fmt.Errorf("unknown command %q; run rule-relay help", command)
	}
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	return nil
}
