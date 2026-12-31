package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"keepwell/internal/config"
	"keepwell/internal/engine"
	"keepwell/internal/schedule"
	"keepwell/internal/store"
	"keepwell/internal/web"
)

func main() {
	rt, err := config.LoadRuntime()
	if err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(filepath.Join(rt.DataDir, "keepwell.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	eng := engine.New(rt, st)
	srv, err := web.New(st, eng)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go (&schedule.Scheduler{Store: st, Engine: eng}).Run(ctx)

	go func() {
		if err := web.ListenAndServe(rt.Listen, srv.Handler()); err != nil {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
}
