package passes

import (
	"context"
	"fmt"
	"net"

	"github.com/cplieger/go/ownersock"
	"github.com/cplieger/go/scheduler/v3/trigger"
)

// ListenTrigger binds the trigger socket at path, which only the app's own user
// reaches, in a folder it makes or that is the app's own.
func ListenTrigger(path string) (net.Listener, error) {
	ln, err := ownersock.Listen(ownersock.Config{Path: path})
	if err != nil {
		return nil, fmt.Errorf("listen on trigger socket: %w", err)
	}
	return ln, nil
}

// RefuseTrigger answers each request on ln at once with reason, for an app that runs no pass,
// until ctx is done, and then closes ln.
func RefuseTrigger(ctx context.Context, ln net.Listener, reason string) error {
	srv := &trigger.Server[Request]{Queue: trigger.NewQueue[Request](QueueCapacity)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for job := range srv.Queue.Jobs() {
			job.Finish(trigger.Result{Reason: reason})
		}
	}()
	err := srv.Serve(ctx, ln)
	srv.Queue.Close()
	<-done
	return err
}
