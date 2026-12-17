package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

var errHTTPServerReplaced = errors.New("HTTP server replaced")

type listenerResult struct {
	conn net.Conn
	err  error
}

type serverHandoffListener struct {
	addr     net.Addr
	accepted chan listenerResult
	replaced chan struct{}
	once     sync.Once
}

func newServerHandoffListener(addr net.Addr) *serverHandoffListener {
	return &serverHandoffListener{
		addr:     addr,
		accepted: make(chan listenerResult),
		replaced: make(chan struct{}),
	}
}

func (l *serverHandoffListener) Accept() (net.Conn, error) {
	select {
	case result := <-l.accepted:
		return result.conn, result.err
	case <-l.replaced:
		return nil, errHTTPServerReplaced
	}
}

func (l *serverHandoffListener) Close() error { return nil }

func (l *serverHandoffListener) Addr() net.Addr { return l.addr }

func (l *serverHandoffListener) retire() {
	l.once.Do(func() { close(l.replaced) })
}

type listenerDispatcher struct {
	listener net.Listener
	current  atomic.Pointer[serverHandoffListener]
	done     chan struct{}
}

func newListenerDispatcher(listener net.Listener) *listenerDispatcher {
	dispatcher := &listenerDispatcher{listener: listener, done: make(chan struct{})}
	go dispatcher.run()
	return dispatcher
}

func (d *listenerDispatcher) run() {
	defer close(d.done)
	for {
		conn, err := d.listener.Accept()
		if err != nil {
			var networkError net.Error
			if errors.As(err, &networkError) && networkError.Timeout() {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			if target := d.current.Load(); target != nil {
				select {
				case target.accepted <- listenerResult{err: err}:
				case <-target.replaced:
				}
			}
			return
		}
		target := d.current.Load()
		if target == nil {
			_ = conn.Close()
			continue
		}
		select {
		case target.accepted <- listenerResult{conn: conn}:
		case <-target.replaced:
			_ = conn.Close()
		}
	}
}

type serverGeneration struct {
	server       *http.Server
	listener     *serverHandoffListener
	serveDone    chan struct{}
	shutdown     chan struct{}
	shutdownOnce sync.Once
}

func newServerGeneration(server *http.Server, listener net.Addr) *serverGeneration {
	return &serverGeneration{
		server:    server,
		listener:  newServerHandoffListener(listener),
		serveDone: make(chan struct{}),
		shutdown:  make(chan struct{}),
	}
}

func (g *serverGeneration) drain() {
	g.shutdownOnce.Do(func() {
		go func() {
			<-g.serveDone
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := g.server.Shutdown(ctx); err != nil {
				_ = g.server.Close()
			}
			close(g.shutdown)
		}()
	})
}

type reloadableHTTPServer struct {
	dispatcher *listenerDispatcher
	factory    func(config.LimitsConfig) *http.Server
	serveTLS   bool
	serveError func(error)
	mu         sync.Mutex
	current    *serverGeneration
	all        []*serverGeneration
}

func (s *reloadableHTTPServer) start(server *http.Server) {
	generation := newServerGeneration(server, s.dispatcher.listener.Addr())
	s.mu.Lock()
	s.current = generation
	s.all = append(s.all, generation)
	s.mu.Unlock()
	s.dispatcher.current.Store(generation.listener)
	s.serve(generation)
}

func (s *reloadableHTTPServer) serve(generation *serverGeneration) {
	go func() {
		defer close(generation.serveDone)
		var err error
		if s.serveTLS {
			err = generation.server.ServeTLS(generation.listener, "", "")
		} else {
			err = generation.server.Serve(generation.listener)
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, errHTTPServerReplaced) && s.serveError != nil {
			s.serveError(err)
		}
	}()
}

func (s *reloadableHTTPServer) replace(limits config.LimitsConfig) {
	server := s.factory(limits)
	generation := newServerGeneration(server, s.dispatcher.listener.Addr())
	s.mu.Lock()
	old := s.current
	s.current = generation
	s.all = append(s.all, generation)
	s.mu.Unlock()
	s.serve(generation)
	s.dispatcher.current.Store(generation.listener)
	if old != nil {
		old.listener.retire()
		old.drain()
	}
}

type reloadableHTTPServerSet struct {
	mu      sync.Mutex
	limits  config.LimitsConfig
	servers []*reloadableHTTPServer
	closed  bool
}

func newReloadableHTTPServerSet(limits config.LimitsConfig) *reloadableHTTPServerSet {
	return &reloadableHTTPServerSet{limits: limits}
}

func serverTimeoutsChanged(current, next config.LimitsConfig) (bool, error) {
	currentValues := []string{current.ReadTimeout, current.WriteTimeout, current.IdleTimeout}
	nextValues := []string{next.ReadTimeout, next.WriteTimeout, next.IdleTimeout}
	changed := false
	for index := range currentValues {
		currentDuration, currentErr := time.ParseDuration(currentValues[index])
		nextDuration, nextErr := time.ParseDuration(nextValues[index])
		if currentErr != nil || nextErr != nil || currentDuration <= 0 || nextDuration <= 0 {
			return false, errors.New("HTTP server timeouts must be positive durations")
		}
		changed = changed || currentDuration != nextDuration
	}
	return changed, nil
}

func (s *reloadableHTTPServerSet) Add(listener net.Listener, factory func(config.LimitsConfig) *http.Server, serveTLS bool, serveError func(error)) error {
	if listener == nil || factory == nil {
		return errors.New("HTTP server listener and factory are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("HTTP server set is shut down")
	}
	server := &reloadableHTTPServer{
		dispatcher: newListenerDispatcher(listener),
		factory:    factory,
		serveTLS:   serveTLS,
		serveError: serveError,
	}
	s.servers = append(s.servers, server)
	server.start(factory(s.limits))
	return nil
}

func (s *reloadableHTTPServerSet) ReloadTimeouts(limits config.LimitsConfig) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("HTTP server set is shut down")
	}
	changed, err := serverTimeoutsChanged(s.limits, limits)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.limits = limits
	servers := append([]*reloadableHTTPServer(nil), s.servers...)
	s.mu.Unlock()
	if !changed {
		return nil
	}
	for _, server := range servers {
		server.replace(limits)
	}
	return nil
}

func (s *reloadableHTTPServerSet) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	servers := append([]*reloadableHTTPServer(nil), s.servers...)
	s.mu.Unlock()

	var generations []*serverGeneration
	for _, server := range servers {
		server.mu.Lock()
		generations = append(generations, server.all...)
		current := server.current
		server.mu.Unlock()
		if current != nil {
			server.dispatcher.current.Store(nil)
			current.listener.retire()
		}
		if err := server.dispatcher.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			return err
		}
	}
	for _, generation := range generations {
		generation.drain()
	}
	for _, generation := range generations {
		select {
		case <-generation.shutdown:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
