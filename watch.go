package main

import (
	"errors"
	"os"
	"os/signal"
	"reflect"
	"time"
)

// Run one pull at a time. Never hold the workspace lock during the wait.
// Only refresh the source selected at launch. Never commit or publish edits.
func watch(app repo, p project, args []string) error {
	interval := time.Minute
	if len(args) >= 2 && args[0] == "--interval" {
		var err error
		interval, err = time.ParseDuration(args[1])
		if err != nil || interval < 5*time.Second {
			return errors.New("expected --interval 5s or longer")
		}
		args = args[2:]
	}
	if len(args) != 0 && (len(args) != 2 || args[0] != "--source") {
		return errors.New("usage: specko watch [--interval 1m] [--source ID]")
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	defer signal.Stop(stop)
	for {
		current, err := config(app)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, p) {
			return errors.New("project configuration changed; restart watch")
		}
		if err := projectRun(app, p, "pull", append([]string(nil), args...)); err != nil {
			return err
		}
		select {
		case <-stop:
			return nil
		case <-time.After(interval):
		}
	}
}
