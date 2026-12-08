package webui

import (
	"errors"
	"fmt"
	"time"

	dissy "github.com/JesperBuusNielsen/dissy-course"
)

// LecturePlaybackStatus tells the browser to observe a launcher-driven demo.
// It does not grant the browser a way to enable automatic message delivery.
type LecturePlaybackStatus struct {
	Running bool `json:"running"`
}

// lecturePlayback belongs to the presentation driver. A Go launcher supplies
// its animation interval and the browser observes the resulting scheduler
// actions.
type lecturePlayback struct {
	interval    time.Duration
	nextReceive time.Time
	started     bool
	running     bool
	closed      bool
	wake        chan struct{}
	stop        chan struct{}
	done        chan struct{}
}

// SetLecturePlayback enables a presentation-only driver before serving the
// explorer. It starts when the first browser opens the page and restarts with
// Reset. Local actor work runs between paced message deliveries. The interval
// is animation pacing, not a protocol timeout or simulated network latency.
//
// Only an explicit Go launcher can enable this. There is no browser setting or
// HTTP endpoint for it, and ordinary student activities keep manual deliveries.
func (server *Server) SetLecturePlayback(interval time.Duration) error {
	if interval <= 0 {
		return fmt.Errorf("lecture delivery interval must be positive")
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.lecture != nil {
		return fmt.Errorf("lecture playback is already configured")
	}
	if server.challenge != nil {
		return fmt.Errorf("lecture playback cannot drive a certificate challenge")
	}
	server.lecture = &lecturePlayback{
		interval: interval,
		wake:     make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go server.runLecture(server.lecture)
	return nil
}

// startLecture starts an enabled demonstration on the first visit to the
// explorer page.
func (server *Server) startLecture() {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.lecture == nil || server.lecture.started || server.lecture.closed {
		return
	}
	server.lecture.started = true
	server.restartLectureLocked()
}

// restartLectureLocked resets the pacing for the next delivery and wakes the
// driver after a fresh start or reset.
func (server *Server) restartLectureLocked() {
	lecture := server.lecture
	if lecture == nil || !lecture.started || lecture.closed {
		return
	}
	lecture.running = true
	lecture.nextReceive = time.Now().Add(lecture.interval)
	select {
	case lecture.wake <- struct{}{}:
	default:
	}
}

// runLecture services the playback timer and yields the explorer lock between
// visits so the timeline can be inspected as it develops.
func (server *Server) runLecture(lecture *lecturePlayback) {
	defer close(lecture.done)
	for {
		select {
		case <-lecture.stop:
			return
		case <-lecture.wake:
		}
		ticker := time.NewTicker(20 * time.Millisecond)
		for running := true; running; {
			select {
			case <-lecture.stop:
				ticker.Stop()
				return
			case <-ticker.C:
				server.mu.Lock()
				server.advanceLectureLocked(time.Now())
				running = lecture.running
				server.mu.Unlock()
			}
		}
		ticker.Stop()
	}
}

// Each visit to the driver does bounded local work so HTTP and persistence can
// acquire the lock between visits. Reaching this scheduling quantum merely
// yields; it never fails or abandons protocol work.
func (server *Server) advanceLectureLocked(now time.Time) {
	lecture := server.lecture
	if lecture == nil || !lecture.running || lecture.closed {
		return
	}
	for range 16 {
		server.observeFailureLocked()
		if server.failure != "" || server.scheduler.Breakdown() != "" {
			lecture.running = false
			return
		}
		actions := server.scheduler.Actions()
		var chosen dissy.Action
		for _, action := range actions {
			if action.Kind == dissy.ActionReplay || (action.Kind == dissy.ActionStep && !server.byID[action.Party].Controlled(action.SID)) {
				chosen = action
				break
			}
		}
		if chosen.Kind == "" {
			for _, action := range actions {
				if action.Kind == dissy.ActionReceive {
					if now.Before(lecture.nextReceive) {
						return
					}
					chosen = action
					break
				}
			}
		}
		if chosen.Kind == "" {
			if !server.persistencePendingLocked() {
				lecture.running = false
			}
			return
		}
		err := server.runAction(func() error { return server.scheduler.Execute(chosen) })
		if errors.Is(err, dissy.ErrActionUnavailable) {
			return // Reinspect current choices on the next visit.
		}
		err = server.completeActionLocked(err)
		if err != nil {
			if server.failure == "" && server.scheduler.Breakdown() == "" {
				server.failure = err.Error()
			}
			lecture.running = false
			return
		}
		if chosen.Kind == dissy.ActionReceive {
			lecture.nextReceive = now.Add(lecture.interval)
			return
		}
	}
}
