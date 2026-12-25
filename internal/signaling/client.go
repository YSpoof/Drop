package signaling

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ErrUnsupported means that the server rejected the hello of the client, most
// likely because it speaks another protocol version.
var ErrUnsupported = errors.New("signaling: the server does not support this client")

// Client is a connection to a signaling server that has completed the
// handshake. It does not reconnect. Its methods may be called from several
// goroutines at once, except that only one may call Receive.
type Client struct {
	ws       *websocket.Conn
	stopPing context.CancelFunc
	pinging  sync.WaitGroup
}

// Dial connects to the signaling endpoint at url, sends hello and waits for the
// answer of the server. It sets hello.V itself. It fails with ErrUnsupported
// when the server rejects the hello. ctx bounds only the handshake.
func Dial(ctx context.Context, url string, hello Hello) (*Client, Welcome, error) {
	return dial(ctx, url, hello, PingInterval)
}

// dial is Dial with a ping interval that tests can shorten.
func dial(ctx context.Context, url string, hello Hello, pingInterval time.Duration) (*Client, Welcome, error) {
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		return nil, Welcome{}, fmt.Errorf("signaling: dial: %w", err)
	}
	ws.SetReadLimit(MaxMessageSize)
	c := &Client{ws: ws}
	welcome, err := c.handshake(ctx, hello)
	if err != nil {
		ws.CloseNow()
		return nil, Welcome{}, err
	}
	pingCtx, stopPing := context.WithCancel(context.Background())
	c.stopPing = stopPing
	c.pinging.Go(func() { c.ping(pingCtx, pingInterval) })
	return c, welcome, nil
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
// After the server closed the connection, the error wraps a
// websocket.CloseError, or the network error when there was no close handshake.
// Receive also fails after Close.
func (c *Client) Receive(ctx context.Context) (Message, error) {
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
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

// Close ends the connection. It waits up to 10 seconds for a server that does
// not answer.
func (c *Client) Close() error {
	c.stopPing()
	err := c.ws.Close(websocket.StatusNormalClosure, "")
	c.pinging.Wait()
	return err
}

// ping keeps the connection alive until ctx ends or a ping cannot be sent.
func (c *Client) ping(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		// Not derived from ctx: ending a write early would break the closing
		// handshake of Close.
		sendCtx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		err := c.Send(sendCtx, Ping{})
		cancel()
		if err != nil {
			return
		}
	}
}
