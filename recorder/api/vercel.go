package handler

import (
	"context"
	"crypto/tls"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/valyala/fasthttp"
)

type requestContextKey struct{}
type requestContext struct{ context.Context }

func useRequestContext(c fiber.Ctx) error {
	if ctx, ok := c.RequestCtx().UserValue(requestContextKey{}).(requestContext); ok {
		c.SetContext(ctx.Context)
	}
	return c.Next()
}

// Fiber v3.7.0's FiberApp adaptor does not forward r.Context(). Adapt this
// buffered API directly so the context travels with the request, not a header.
func vercelHandler(app *fiber.App) http.HandlerFunc {
	serve := app.Handler()
	bodyLimit := int64(app.Config().BodyLimit)
	return func(w http.ResponseWriter, r *http.Request) {
		r = restorePublicRoute(r)
		if r.ContentLength > bodyLimit {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}

		ctx := new(fasthttp.RequestCtx)
		conn := requestConn{local: &net.TCPAddr{}, remote: &net.TCPAddr{}}
		if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok && addr != nil {
			conn.local = addr
		}
		if addr, err := net.ResolveTCPAddr("tcp", r.RemoteAddr); err == nil && addr != nil {
			conn.remote = addr
		}
		if r.TLS != nil {
			ctx.Init2(&tlsRequestConn{requestConn: conn, state: *r.TLS}, log.Default(), true)
		} else {
			ctx.Init2(&conn, log.Default(), true)
		}
		defer ctx.Request.Reset()
		defer ctx.Response.Reset()
		defer ctx.ResetUserValues()

		req := &ctx.Request
		req.Header.SetMethod(r.Method)
		req.Header.SetHost(r.Host)
		if r.Proto != "" {
			req.Header.SetProtocol(r.Proto)
		}
		target := r.RequestURI
		if r.URL != nil && !strings.HasPrefix(target, "/") {
			target = r.URL.RequestURI()
		}
		req.SetRequestURI(target)
		for key, values := range r.Header {
			switch strings.ToLower(key) {
			case "host", "content-length", "transfer-encoding", "trailer":
				continue
			}
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
		if r.Body != nil && r.Body != http.NoBody {
			body, err := io.ReadAll(io.LimitReader(r.Body, min(bodyLimit, math.MaxInt64-1)+1))
			if err != nil {
				http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
				return
			}
			if int64(len(body)) > bodyLimit {
				http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
				return
			}
			req.SetBodyRaw(body)
			req.Header.SetContentLength(len(body))
		} else if r.Body == http.NoBody {
			req.Header.SetContentLength(0)
		}

		ctx.SetUserValue(requestContextKey{}, requestContext{r.Context()})
		serve(ctx)
		for key, value := range ctx.Response.Header.All() {
			w.Header().Add(string(key), string(value))
		}
		w.WriteHeader(ctx.Response.StatusCode())
		_, _ = w.Write(ctx.Response.Body())
	}
}

type requestConn struct {
	local, remote net.Addr
}

func (*requestConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (*requestConn) Write(p []byte) (int, error)      { return len(p), nil }
func (*requestConn) Close() error                     { return nil }
func (c *requestConn) LocalAddr() net.Addr            { return c.local }
func (c *requestConn) RemoteAddr() net.Addr           { return c.remote }
func (*requestConn) SetDeadline(time.Time) error      { return nil }
func (*requestConn) SetReadDeadline(time.Time) error  { return nil }
func (*requestConn) SetWriteDeadline(time.Time) error { return nil }

type tlsRequestConn struct {
	requestConn
	state tls.ConnectionState
}

func (*tlsRequestConn) Handshake() error                       { return nil }
func (c *tlsRequestConn) ConnectionState() tls.ConnectionState { return c.state }
