package receiver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/coder/websocket"
	vmess "github.com/metacubex/sing-vmess"
	M "github.com/metacubex/sing/common/metadata"
)

// A stream keeps the same exit even when another line is selected later.
type exit struct {
	proxy string
	line  *vmessLine
}

func (e exit) dial(ctx context.Context, address string) (net.Conn, error) {
	if e.line == nil {
		return dialOutbound(ctx, address, e.proxy)
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	c, _, err := e.line.dial(ctx, address)
	return c, err
}

type wsStream struct {
	net.Conn
	socket *websocket.Conn
}

func (c *wsStream) Close() error { return c.socket.CloseNow() }

// Only the node address is dialled by the operating system. The destination
// stays a VMess address, including when it is a private DNS name.
func (line vmessLine) connect(ctx context.Context) (net.Conn, error) {
	e := line.Endpoint
	d := &net.Dialer{}
	if line.Subscribed {
		d.ControlContext = publicSocket
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: e.SNI}
	switch e.Transport {
	case "tcp":
		if e.TLS {
			return (&tls.Dialer{NetDialer: d, Config: config}).DialContext(ctx, "tcp", e.Address)
		}
		return d.DialContext(ctx, "tcp", e.Address)
	case "ws":
		scheme := "ws"
		if e.TLS {
			scheme = "wss"
		}
		client := &http.Client{
			Transport:     &http.Transport{Proxy: nil, DialContext: d.DialContext, TLSClientConfig: config, MaxResponseHeaderBytes: 64 << 10},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		ws, _, err := websocket.Dial(ctx, scheme+"://"+e.Address+e.Path, &websocket.DialOptions{HTTPClient: client, Host: e.Host})
		if err != nil {
			return nil, err
		}
		stream := websocket.NetConn(context.Background(), ws, websocket.MessageBinary)
		ws.SetReadLimit(8 << 20)
		return &wsStream{stream, ws}, nil
	default:
		return nil, errors.New("不支持的传输方式")
	}
}

func elapsed(start time.Time) int64 { return max(1, time.Since(start).Milliseconds()) }

func (line vmessLine) dial(ctx context.Context, address string) (net.Conn, int64, error) {
	e := line.Endpoint
	client, err := vmess.NewClient(e.UUID, e.Cipher, e.AlterID)
	if err != nil {
		return nil, 0, errors.New("VMess 线路配置无效")
	}
	start := time.Now()
	raw, err := line.connect(ctx)
	if err != nil {
		return nil, 0, errors.New("无法连接 VMess 节点，请检查线路与 TLS 配置")
	}
	ms := elapsed(start)
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	c, err := client.DialConn(raw, M.ParseSocksaddr(address))
	if !stop() || err != nil || ctx.Err() != nil {
		raw.Close()
		return nil, ms, errors.New("VMess 请求发送失败")
	}
	return c, ms, nil
}

type measurement struct {
	At      int64  `json:"at"`
	Connect int64  `json:"connect"`
	Latency int64  `json:"latency"`
	Error   string `json:"error"`
}

// RoundTrip issues exactly one HTTPS request. The transport can only dial
// over this node, with no environment proxy, redirects or direct retries.
func measure(ctx context.Context, line vmessLine, raw string, roots *x509.CertPool) (result measurement) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	defer func() { result.At = now() }()
	u, err := url.Parse(raw)
	if err != nil || !validProbeURL(raw) {
		result.Error = "检测地址无效"
		return
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	start := time.Now()
	c, ms, err := line.dial(ctx, net.JoinHostPort(u.Hostname(), port))
	result.Connect = ms
	if err != nil {
		result.Error = err.Error()
		return
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	secure := tls.Client(c, &tls.Config{ServerName: u.Hostname(), RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err = secure.HandshakeContext(ctx); err != nil {
		result.Error = "检测站点 TLS 握手失败，请检查节点凭据和目标证书"
		return
	}
	tr := &http.Transport{
		Proxy: nil, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10,
		DialTLSContext: func(context.Context, string, string) (net.Conn, error) { return secure, nil },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		result.Error = "检测请求无效"
		return
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		result.Error = "检测站点未响应"
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		result.Error = "检测站点返回 " + http.StatusText(resp.StatusCode)
		return
	}
	result.Latency = elapsed(start)
	return
}
