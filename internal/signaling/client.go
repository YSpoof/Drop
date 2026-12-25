package signaling

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// PongTimeout is how long the server may stay silent after a ping of the client.
const PongTimeout = 5 * time.Second

var (
	// ErrUnsupported means that the server rejected the hello of the client,
	// most likely because it speaks another protocol version.
	ErrUnsupported = errors.New("signaling: the server does not support this client")
	// ErrServerSilent means that the client closed the connection because
	// nothing arrived within PongTimeout after a ping.
	ErrServerSilent = errors.New("signaling: the server is silent")
)

// Client is a connection to a signaling server that has completed the
// handshake. It does not reconnect. Its methods may be called from several
// goroutines at once, except that only one may call Receive.
type Client struct {
	pingInterval time.Duration
	pongTimeout  time.Duration

	ws       *websocket.Conn
	stopPing context.CancelFunc
	pinging  sync.WaitGroup
	reads    atomic.Uint64 // goes up when a read starts and when it ends: odd while one waits
	silent   atomic.Bool   // set before the client closes a silent connection
}

// Dial connects to the signaling endpoint at url, sends hello and waits for the
// answer of the server. It sets hello.V itself. It fails with ErrUnsupported
// when the server rejects the hello. ctx bounds only the handshake.
func Dial(ctx context.Context, url string, hello Hello) (*Client, Welcome, error) {
	c := &Client{pingInterval: PingInterval, pongTimeout: PongTimeout}
	welcome, err := c.dial(ctx, url, hello)
	if err != nil {
		return nil, Welcome{}, err
	}
	return c, welcome, nil
}

// dial connects a Client that has only its durations set.
func (c *Client) dial(ctx context.Context, url string, hello Hello) (Welcome, error) {
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		return Welcome{}, fmt.Errorf("signaling: dial: %w", err)
	}
	ws.SetReadLimit(MaxMessageSize)
	c.ws = ws
	welcome, err := c.handshake(ctx, hello)
	if err != nil {
		ws.CloseNow()
		return Welcome{}, err
	}
	pingCtx, stopPing := context.WithCancel(context.Background())
	c.stopPing = stopPing
	c.pinging.Go(func() { c.ping(pingCtx) })
	return welcome, nil
}

func (c *Client) handshake(ctx context.Context, hello Hello) (Welcome, error) {
	hello.V = ProtocolVersion
	if err := c.Send(ctx, hello); err != nil {
		return Welcome{}, err
	}
	for {
		m, err := c.Receive(ctx)
		if err != nil {
			return Welcome{}, err
		}
		switch m := m.(type) {
		case Welcome:
			return m, nil
		case Unsupported:
			return Welcome{}, fmt.Errorf("%w: it speaks protocol version %d", ErrUnsupported, m.V)
		}
	}
}

// Send sends one message. The connection is closed when ctx ends before the
// message is sent.
func (c *Client) Send(ctx context.Context, m Message) error {
	data, err := Encode(m)
	if err != nil {
		return err
	}
	if err := c.ws.Write(ctx, websocket.MessageText, data); err != nil {
		return fmt.Errorf("signaling: send: %w", err)
	}
	return nil
}

// Receive returns the next message other than pong and skips frames that are
// not a known message. The connection is closed when ctx ends first.
//
// After the server closed the connection, the error wraps the network error, or
// a websocket.CloseError when a proxy or the server sent a close frame.
// It wraps ErrServerSilent after the client gave up a silent server, which it
// can notice only while a Receive is waiting. Receive also fails after Close.
func (c *Client) Receive(ctx context.Context) (Message, error) {
	for {
		c.reads.Add(1)
		_, data, err := c.ws.Read(ctx)
		c.reads.Add(1)
		if err != nil {
			if c.silent.Load() {
				err = ErrServerSilent
			}
			return nil, fmt.Errorf("signaling: receive: %w", err)
		}
		m, err := Decode(data)
		if err != nil {
			continue
		}
		if _, ok := m.(Pong); ok {
			continue
		}
		return m, nil
	}
}

// Alive checks that the server still answers, with a WebSocket protocol ping. It
// returns an error when the answer does not arrive before ctx ends, which means
// that the connection is dead even if it looks open, as after a network change.
// Receive must be running at the same time: it reads the answer.
func (c *Client) Alive(ctx context.Context) error {
	if err := c.ws.Ping(ctx); err != nil {
		return fmt.Errorf("signaling: alive: %w", err)
	}
	return nil
}

// Close ends the connection at once, without a closing handshake: a handshake
// would wait for a server that may be unreachable, which is the usual reason
// to close and dial again.
func (c *Client) Close() error {
	c.stopPing()
	err := c.ws.CloseNow()
	c.pinging.Wait()
	return err
}

// ping keeps the connection alive until ctx ends or a ping cannot be sent, and
// closes it when the server is silent after a ping.
func (c *Client) ping(ctx context.Context) {
	ticker := time.NewTicker(c.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		// The server is silent if one read waits all the time from here to the
		// timeout. Without a waiting read nobody knows what has arrived.
		read := c.reads.Load()
		time.AfterFunc(c.pongTimeout, func() {
			if read%2 == 1 && c.reads.Load() == read {
				c.silent.Store(true)
				c.ws.CloseNow()
			}
		})
		// Not derived from ctx: the library closes a connection whose write
		// is cancelled.
		sendCtx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		err := c.Send(sendCtx, Ping{})
		cancel()
		if err != nil {
			return
		}
	}
}
