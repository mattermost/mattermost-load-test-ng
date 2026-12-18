// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

package ssh

import (
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// noDeadlineConn behaves like an SSH channel connection.
type noDeadlineConn struct{ net.Conn }

var errNoDeadline = errors.New("ssh: tcpChan: deadline not supported")

func (noDeadlineConn) SetDeadline(time.Time) error      { return errNoDeadline }
func (noDeadlineConn) SetReadDeadline(time.Time) error  { return errNoDeadline }
func (noDeadlineConn) SetWriteDeadline(time.Time) error { return errNoDeadline }

func pipe(t *testing.T) (net.Conn, net.Conn) {
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	conn, err := withDeadlines(noDeadlineConn{a}, nil)
	require.NoError(t, err)
	return conn, b
}

func TestDeadlineConn(t *testing.T) {
	t.Run("a passed deadline unblocks reads", func(t *testing.T) {
		conn, _ := pipe(t)
		require.NoError(t, conn.SetDeadline(time.Now().Add(50*time.Millisecond)))
		start := time.Now()
		_, err := conn.Read(make([]byte, 1))
		require.Error(t, err)
		require.Less(t, time.Since(start), 5*time.Second)
	})

	t.Run("a cleared deadline keeps the connection", func(t *testing.T) {
		conn, peer := pipe(t)
		require.NoError(t, conn.SetDeadline(time.Now().Add(50*time.Millisecond)))
		require.NoError(t, conn.SetDeadline(time.Time{}))
		time.Sleep(150 * time.Millisecond)
		go func() { _, _ = peer.Write([]byte("x")) }()
		buf := make([]byte, 1)
		n, err := conn.Read(buf)
		require.NoError(t, err)
		require.Equal(t, "x", string(buf[:n]))
	})

	t.Run("the earliest of the read and write deadlines applies", func(t *testing.T) {
		conn, _ := pipe(t)
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Hour)))
		require.NoError(t, conn.SetWriteDeadline(time.Now().Add(50*time.Millisecond)))
		_, err := conn.Write([]byte("x"))
		require.Error(t, err)
	})

	t.Run("dial errors are returned", func(t *testing.T) {
		boom := errors.New("boom")
		conn, err := withDeadlines(nil, boom)
		require.Nil(t, conn)
		require.ErrorIs(t, err, boom)
	})
}
