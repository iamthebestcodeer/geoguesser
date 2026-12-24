// Geoguesser finds where a sound was heard from the aircraft in it.
//
//	geoguesser           the app
//	geoguesser collect   keep the last six hours of flights, without a window
//	geoguesser bench     measure the solver on simulated recordings
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"geoguesser/internal/flights"
)

func main() {
	log.SetFlags(log.Ltime)
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "":
		err = runApp()
	case "collect":
		err = collect()
	case "last":
		err = last(os.Args[2:])
	case "real":
		err = realBench(os.Args[2:])
	case "phones":
		err = phoneBench(os.Args[2:])
	case "bench":
		err = bench(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q: use collect or bench, or none for the app", cmd)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func openStore() (*flights.Store, string, error) {
	dir, err := flights.DefaultDir()
	if err != nil {
		return nil, "", err
	}
	s, err := flights.Open(dir)
	return s, dir, err
}

func collect() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, dir, err := openStore()
	if err != nil {
		return err
	}
	defer store.Close()
	log.Printf("collecting into %s", dir)
	n := 0
	return flights.Collect(ctx, store, func(st flights.Status) {
		if st.Err != nil {
			log.Print(st.Err)
		}
		if n++; n%20 == 1 {
			from, to := store.Span()
			log.Printf("%d aircraft, window %s", st.Aircraft, to.Sub(from).Round(1e9))
		}
	})
}
