package server

import (
	"context"
	"errors"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/MongooseMoo/turnover"
)

// pausableListener is a listener that can stop accepting and go on later, here
// or in another process. Clients that connect meanwhile wait in the system's
// queue.
type pausableListener struct {
	forWebSocket bool // turnover's WebSocket package needs turnover connections
	received     bool // from another process

	mu       sync.Mutex
	listener *net.TCPListener
	paused   chan struct{} // closed when the pause ends; nil without a pause
	parked   chan struct{} // closed when Accept waits for the end of the pause
	given    bool          // another process has the socket
	closed   bool
}

func (l *pausableListener) current() (listener *net.TCPListener, paused chan struct{}, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, nil, net.ErrClosed
	}
	if l.paused != nil && l.parked != nil {
		close(l.parked)
		l.parked = nil
	}
	return l.listener, l.paused, nil
}

func (l *pausableListener) Accept() (net.Conn, error) {
	for {
		listener, paused, err := l.current()
		if err != nil {
			return nil, err
		}
		if paused != nil {
			<-paused
			continue
		}
		socket, err := listener.AcceptTCP()
		if err != nil {
			if _, paused, closed := l.current(); closed == nil && paused != nil {
				continue
			}
			return nil, err
		}
		if l.received {
			// Package net forgets that this listener was made without keepalive.
			_ = socket.SetKeepAlive(false)
		}
		if l.forWebSocket {
			return turnover.Wrap(socket)
		}
		return socket, nil
	}
}

func (l *pausableListener) Addr() net.Addr {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.listener.Addr()
}

func (l *pausableListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return net.ErrClosed
	}
	l.closed = true
	if l.paused != nil {
		close(l.paused)
		l.paused = nil
	}
	return l.listener.Close()
}

// pause stops accepting. parked is closed once an Accept that was under way has
// returned its connection and the next one waits.
func (l *pausableListener) pause() (parked <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := make(chan struct{})
	l.paused, l.parked = make(chan struct{}), ch
	_ = l.listener.SetDeadline(time.Unix(1, 0)) // fails only on a closed listener
	return ch
}

// send gives the paused listener to the process at the other end of link.
func (l *pausableListener) send(ctx context.Context, link *turnover.Link) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return net.ErrClosed
	}
	err := link.SendListener(ctx, l.listener, nil)
	l.given = err == nil
	return err
}

// rebindTime is how long resume tries to get a port back from a process that
// failed to take over and is exiting.
const rebindTime = 10 * time.Second

// resume goes on accepting. If the socket was given away it binds a new one.
func (l *pausableListener) resume() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.paused == nil {
		return nil
	}
	var err error
	if l.given {
		var listener net.Listener
		address := l.listener.Addr()
		for deadline := time.Now().Add(rebindTime); ; time.Sleep(20 * time.Millisecond) {
			listener, err = listenTCP(networkOf(address), address.String())
			if err == nil || time.Now().After(deadline) {
				break
			}
		}
		if err == nil {
			l.listener, l.given, l.received = listener.(*net.TCPListener), false, false
		}
	} else {
		err = l.listener.SetDeadline(time.Time{})
	}
	l.closed = err != nil
	close(l.paused)
	l.paused = nil
	return err
}

func networkOf(address net.Addr) string {
	if tcp, ok := address.(*net.TCPAddr); ok && tcp.IP.To4() == nil {
		return "tcp6"
	}
	return "tcp4"
}

func listenTCP(network, address string) (net.Listener, error) {
	listen := net.ListenConfig{KeepAlive: -1}
	return listen.Listen(context.Background(), network, address)
}

// setupGrace is how long pauseListeners waits for clients whose TLS or HTTP
// handshake is under way. One that takes longer has to connect again.
const setupGrace = 2 * time.Second

// pauseListeners stops accepting on every listener.
func (cm *ConnectionManager) pauseListeners(ctx context.Context) []*listenerRecord {
	ctx, cancel := context.WithTimeout(ctx, setupGrace)
	defer cancel()
	cm.mu.Lock()
	var records []*listenerRecord
	var parked []<-chan struct{}
	// Oldest first, so that an upgraded server adopts them in the same order.
	for _, record := range slices.Backward(cm.newestListenersLocked()) {
		if l, ok := record.listener.(*pausableListener); ok {
			records = append(records, record)
			if ch := l.pause(); record.accepting {
				parked = append(parked, ch)
			}
		}
	}
	cm.mu.Unlock()
	for _, ch := range parked {
		select {
		case <-ch:
		case <-ctx.Done():
		}
	}
	_ = pollUntil(ctx, func() bool {
		cm.mu.Lock()
		defer cm.mu.Unlock()
		return cm.settingUp == 0
	})
	return records
}

func resumeListeners(records []*listenerRecord) error {
	var errs []error
	for _, record := range records {
		errs = append(errs, record.listener.(*pausableListener).resume())
	}
	return errors.Join(errs...)
}

// pollUntil waits until done returns true.
func pollUntil(ctx context.Context, done func() bool) error {
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !done() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return nil
}
