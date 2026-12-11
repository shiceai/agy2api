package antigravity

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// closedAddr 返回一个没人监听的本机地址：连上去立即被拒。
func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

// dropConns 起一个接上连接就断开的监听，返回地址：TCP 能连上，TLS 握手失败。
func dropConns(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return l.Addr().String()
}

// sentThenClosed 起一个读完请求后不回应就断开的上游，返回地址和收到的请求数：请求已经到了上游。
func sentThenClosed(t *testing.T) (string, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = io.ReadAll(r.Body)
		if c, _, err := http.NewResponseController(w).Hijack(); err == nil {
			c.Close()
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &n
}

// 生成请求没发到上游（连不上上游或代理、TLS 握手失败）时报 NotSentError，原错误（如代理故障）和错误文字不变；
// 请求已经发出去之后断开的不算，基址回退时只要有一个基址发出去过也不算。
func TestGenerateNotSent(t *testing.T) {
	generate := func(proxy string, bases ...string) error {
		t.Helper()
		resp, err := NewClient(Options{UpstreamBases: bases}).Generate(context.Background(), proxy, "at", "", []byte(`{}`), false, false)
		if err == nil {
			resp.Body.Close()
			t.Fatalf("经 %q 请求 %v 应失败", proxy, bases)
		}
		return err
	}

	if err := generate("", "http://"+closedAddr(t)); !IsNotSent(err) || IsProxyError(err) {
		t.Fatalf("连不上上游应算没发出去、不是代理故障：%v", err)
	}
	if err := generate("", "https://"+dropConns(t), "https://"+dropConns(t)); !IsNotSent(err) || IsProxyError(err) {
		t.Fatalf("两个基址的 TLS 握手都失败应算没发出去、不是代理故障：%v", err)
	}
	err := generate("http://"+closedAddr(t), "https://upstream.invalid")
	if !IsNotSent(err) || !IsProxyError(err) {
		t.Fatalf("连不上代理应算没发出去，也认得出是代理故障：%v", err)
	}
	if ne := (&NotSentError{Err: err}); ne.Error() != err.Error() {
		t.Fatalf("NotSentError 的文字应和原错误相同：%q", ne.Error())
	}

	sent, n := sentThenClosed(t)
	if err := generate("", sent); IsNotSent(err) || n.Load() != 1 {
		t.Fatalf("请求发出去之后断开不应算没发出去（上游收到 %d 次）：%v", n.Load(), err)
	}
	if err := generate("", sent, "http://"+closedAddr(t)); IsNotSent(err) {
		t.Fatalf("第一个基址发出去过、第二个连不上，不应算没发出去：%v", err)
	}

	// 客户端取消的不算（请求处理由取消的逻辑负责）。
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewClient(Options{UpstreamBases: []string{"http://" + closedAddr(t)}}).Generate(ctx, "", "at", "", []byte(`{}`), false, false); err == nil || IsNotSent(err) {
		t.Fatalf("取消的请求不应算没发出去：%v", err)
	}
}

// 生成请求记下用的连接：第一次新建，第二次复用；基址回退时以最后那次尝试为准；都记下请求发完的时间。
func TestGenerateConn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"response":{"candidates":[]}}`)
	}))
	defer srv.Close()
	c := NewClient(Options{UpstreamBases: []string{"http://" + closedAddr(t), srv.URL}})
	for i, want := range []bool{false, true} {
		before := time.Now()
		resp, err := c.Generate(context.Background(), "", "at", "", []byte(`{}`), false, false)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		conn := resp.Conn
		if conn.Reused != want || conn.Wait < 0 || conn.SentAt.Before(before) || conn.SentAt.After(resp.HeaderAt) {
			t.Fatalf("第 %d 次：复用应为 %v，%+v", i+1, want, conn)
		}
	}
}
