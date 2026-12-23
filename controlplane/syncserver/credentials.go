package syncserver

import (
	"context"
	"crypto/tls"
	"net"
	"time"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
)

// How long the reason of a refusal has to reach the agent.
const hangUpDelay = time.Second

// connectionInfo lets the server close a connection, which gRPC does not offer.
type connectionInfo struct {
	credentials.TLSInfo
	conn net.Conn
}

type closableTLS struct {
	credentials.TransportCredentials
}

// Credentials is TLS for the server that serves ConfigSync.
func Credentials(config *tls.Config) credentials.TransportCredentials {
	return closableTLS{credentials.NewTLS(config)}
}

func (c closableTLS) ServerHandshake(raw net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := c.TransportCredentials.ServerHandshake(raw)
	if err != nil {
		return nil, nil, err
	}
	tlsInfo, _ := info.(credentials.TLSInfo)
	return conn, connectionInfo{TLSInfo: tlsInfo, conn: conn}, nil
}

// hangUp closes the connection of a data plane whose identity is refused. An
// agent opens its next stream on the same connection: it would never present the
// certificate that replaces the refused one.
func hangUp(ctx context.Context) {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return
	}
	if info, ok := p.AuthInfo.(connectionInfo); ok {
		time.AfterFunc(hangUpDelay, func() { _ = info.conn.Close() })
	}
}
