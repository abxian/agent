package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
)

const serviceName = "ShenxianShellAgent"

var version = "shenxian-shell-dev"

func printf(format string, args ...any) {
	log.Printf(format, args...)
}

func main() {
	os.Exit(mainExit())
}

func mainExit() int {
	if len(os.Args) == 3 && os.Args[1] == "service" && os.Args[2] == "install" {
		if err := installLegacyService(); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	}
	path := flag.String("config", "", "path to the local Agent configuration")
	check := flag.Bool("check-config", false, "validate the local configuration and exit")
	printVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *printVersion {
		fmt.Println(version)
		return 0
	}
	if *path == "" || flag.NArg() != 0 {
		flag.Usage()
		return 2
	}
	if *check {
		if _, err := readConfig(*path); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := runPlatform(ctx, *path); err != nil {
		log.Print(err)
		return 1
	}
	return 0
}
