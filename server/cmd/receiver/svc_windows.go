package main

import (
	"context"
	"golang.org/x/sys/windows/svc"
	"log"
)

type receiverService struct{ result error }

func (h *receiverService) Execute(_ []string, requests <-chan svc.ChangeRequest, updates chan<- svc.Status) (bool, uint32) {
	updates <- svc.Status{State: svc.StartPending}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- run(ctx, func() { close(ready) }) }()
	state := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case <-ready:
			ready = nil
			updates <- state
		case req := <-requests:
			switch req.Cmd {
			case svc.Interrogate:
				updates <- state
			case svc.Stop, svc.Shutdown:
				state = svc.Status{State: svc.StopPending}
				updates <- state
				stop()
			}
		case h.result = <-done:
			if h.result != nil {
				return true, 1
			}
			return false, 0
		}
	}
}

func serviceMode() bool {
	service, err := svc.IsWindowsService()
	if err != nil || !service {
		return false
	}
	h := new(receiverService)
	if err = svc.Run("RuleRelayReceiver", h); err != nil {
		log.Fatal(err)
	}
	return true
}
