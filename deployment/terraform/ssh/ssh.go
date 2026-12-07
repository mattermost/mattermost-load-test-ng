// Copyright (c) 2019-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

// Package ssh is a simple wrapper around an ssh.Client
// which implements utilities to be performed with a remote server.
package ssh

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ExtAgent is a wrapper type over agent.ExtendedAgent
// provding a method to return a Client.
type ExtAgent struct {
	agent agent.ExtendedAgent
}

// Client is a wrapper type over a ssh connection
// that takes care of creating a channel and running
// commands in a single method.
type Client struct {
	client *ssh.Client
	IP     string
}

// NewAgent connects to the local ssh agent and validates
// that it has at least one key added. It returns the agent
// if everything looks good.
func NewAgent() (*ExtAgent, error) {
	conn, err := net.Dial("unix", os.Getenv("SSH_AUTH_SOCK"))
	if err != nil {
		return nil, err
	}

	extAgent := agent.NewClient(conn)
	// Check if keys are added.
	keys, err := extAgent.List()
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, errors.New("no identities have been added to the agent. Please run ssh-add")
	}

	return &ExtAgent{agent: extAgent}, nil
}

// NewClientWithPort returns a Client object by dialing
// the ssh agent on the provided port
func (ea *ExtAgent) NewClientWithPort(ip, port, user string) (*Client, error) {
	config := &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{
			ssh.PublicKeysCallback(ea.agent.Signers),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}

	sshc, err := ssh.Dial("tcp", ip+port, config)
	if err != nil {
		return nil, err
	}
	return &Client{client: sshc, IP: ip}, nil
}

// NewClient returns a Client object by dialing
// the ssh agent on port 22
func (ea *ExtAgent) NewClient(user, ip string) (*Client, error) {
	return ea.NewClientWithPort(ip, ":22", user)
}

// newClientWithTimeout returns a Client object by dialing the ssh agent on
// port 22 with the given dial timeout. A zero timeout means no deadline.
func (ea *ExtAgent) newClientWithTimeout(user, ip string, timeout time.Duration) (*Client, error) {
	config := &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{
			ssh.PublicKeysCallback(ea.agent.Signers),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         timeout,
	}

	sshc, err := ssh.Dial("tcp", ip+":22", config)
	if err != nil {
		return nil, err
	}
	return &Client{client: sshc, IP: ip}, nil
}

// NewClientWithRetry attempts to create an SSH client connection with exponential
// backoff, retrying until the given timeout is reached. The backoff starts at 2s
// and doubles each attempt, capped at 30s.
func (ea *ExtAgent) NewClientWithRetry(user, ip string, timeout time.Duration) (*Client, error) {
	deadline := time.Now().Add(timeout)
	backoff := 2 * time.Second
	const maxBackoff = 30 * time.Second

	var lastErr error
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}

		// Cap per-attempt timeout to the current backoff interval or remaining time,
		// whichever is smaller, so a single dial cannot block past the deadline.
		dialTimeout := min(backoff, remaining)

		client, err := ea.newClientWithTimeout(user, ip, dialTimeout)
		if err == nil {
			return client, nil
		}
		lastErr = err

		remaining = time.Until(deadline)
		if remaining <= 0 || remaining < backoff {
			break
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
	return nil, fmt.Errorf("ssh connection to %s timed out after %s: %w", ip, timeout, lastErr)
}

// RunCommand runs a given command in a new ssh session.
func (sshc *Client) RunCommand(cmd string) ([]byte, error) {
	sess, err := sshc.client.NewSession()
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	return sess.CombinedOutput(cmd)
}

// StartCommand starts a given command in a new ssh session. Unlike RunCommand
// this command does not wait command to finish. This is needed for running
// commands in the background.
func (sshc *Client) StartCommand(cmd string) error {
	sess, err := sshc.client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()

	return sess.Start(cmd)
}

// Upload uploads a given src object to a given destination file.
func (sshc *Client) Upload(src io.Reader, dst string, sudo bool) ([]byte, error) {
	sftpClient, err := sftp.NewClient(sshc.client)
	if err != nil {
		return nil, fmt.Errorf("failed to create SFTP client: %w", err)
	}
	defer sftpClient.Close()

	// For sudo operations and to avoid permission errors we need to upload the file to the temp folder and then
	// move it to the destination with sudo using a command.
	if sudo {
		randomBytes := make([]byte, 8)
		if _, err := rand.Read(randomBytes); err != nil {
			return nil, fmt.Errorf("failed to generate random filename: %w", err)
		}
		tempDst := filepath.Join("/tmp", "upload_"+hex.EncodeToString(randomBytes)+".tmp")
		dstFile, err := sftpClient.Create(tempDst)
		if err != nil {
			return nil, fmt.Errorf("failed to create temp file '%s': %w", tempDst, err)
		}
		defer dstFile.Close()

		_, err = io.Copy(dstFile, src)
		if err != nil {
			sftpClient.Remove(tempDst)
			return nil, fmt.Errorf("failed to upload file: %w", err)
		}

		// Move temp file to final destination with sudo
		cmd := fmt.Sprintf("sudo mv %q %q", tempDst, dst)
		return sshc.RunCommand(cmd)
	}

	// Direct upload without sudo
	dstFile, err := sftpClient.Create(dst)
	if err != nil {
		return nil, fmt.Errorf("failed to create destination file %q: %w", dst, err)
	}
	defer dstFile.Close()

	_, err = io.Copy(dstFile, src)
	if err != nil {
		return nil, fmt.Errorf("failed to upload file: %w", err)
	}

	return nil, nil
}

// UploadFile uploads a given file path to a given destination file.
func (sshc *Client) UploadFile(src, dst string, sudo bool) ([]byte, error) {
	f, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return sshc.Upload(f, dst, sudo)
}

// Download downloads a given src remote filepath to a given dst writer.
func (sshc *Client) Download(src string, dst io.Writer, sudo bool) error {
	if strings.ContainsAny(src, `'\`) {
		// TODO: copied from load-test repo. Need to be improved
		// by using an actual sftp library.
		return errors.New("shell quoting not actually implemented. don't use weird paths")
	}

	cmd := fmt.Sprintf("cat '%s'", src)
	if sudo {
		cmd = fmt.Sprintf("sudo su -c %q", cmd)
	}

	return sshc.RunStreaming(cmd, dst)
}

// RunStreaming runs cmd in a new ssh session and streams its stdout to dst as
// it is produced. On failure, the returned error includes the tail of the
// command's stderr.
func (sshc *Client) RunStreaming(cmd string, dst io.Writer) error {
	return sshc.RunStreamingContext(context.Background(), cmd, dst)
}

// RunStreamingContext is RunStreaming, closing the session (which ends the
// remote command) when ctx is done.
func (sshc *Client) RunStreamingContext(ctx context.Context, cmd string, dst io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sess, err := sshc.client.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Signal(ssh.SIGTERM)
			sess.Close()
		case <-done:
		}
	}()

	stderr := &tailBuffer{max: 4096}
	sess.Stdout = dst
	sess.Stderr = stderr

	if err := sess.Run(cmd); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}

	return nil
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = b.buf[len(b.buf)-b.max:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	return string(b.buf)
}

// Close closes the underlying connection.
func (sshc *Client) Close() error {
	return sshc.client.Close()
}

// DialContextF returns the underlying client's DialContext function
func (sshc *Client) DialContextF() func(context.Context, string, string) (net.Conn, error) {
	return sshc.client.DialContext
}

// Forward accepts connections on listener and tunnels each of them through the
// SSH connection to remoteAddr, until ctx is done or the listener is closed.
// onErr, if not nil, is called with errors dialing the remote address.
func (sshc *Client) Forward(ctx context.Context, listener net.Listener, remoteAddr string, onErr func(error)) {
	go func() {
		<-ctx.Done()
		listener.Close()
	}()
	for {
		localConn, err := listener.Accept()
		if err != nil {
			return
		}
		go func(lc net.Conn) {
			defer lc.Close()
			remoteConn, err := sshc.client.DialContext(ctx, "tcp", remoteAddr)
			if err != nil {
				if onErr != nil {
					onErr(fmt.Errorf("failed to dial %s: %w", remoteAddr, err))
				}
				return
			}
			defer remoteConn.Close()

			done := make(chan struct{}, 2)
			go func() {
				_, _ = io.Copy(remoteConn, lc)
				done <- struct{}{}
			}()
			go func() {
				_, _ = io.Copy(lc, remoteConn)
				done <- struct{}{}
			}()
			<-done
		}(localConn)
	}
}

// Dialer adapts the SSH connection to the dialer interfaces of database
// drivers such as lib/pq, so connections are made from the remote host. Its
// connections support deadlines (see deadlineConn).
type Dialer struct {
	Client *Client
}

// Dial dials address from the remote host.
func (d Dialer) Dial(network, address string) (net.Conn, error) {
	return withDeadlines(d.Client.client.Dial(network, address))
}

// DialTimeout dials address from the remote host with a timeout.
func (d Dialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return withDeadlines(d.Client.client.DialContext(ctx, network, address))
}

// DialContext dials address from the remote host.
func (d Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return withDeadlines(d.Client.client.DialContext(ctx, network, address))
}

func withDeadlines(conn net.Conn, err error) (net.Conn, error) {
	if err != nil {
		return nil, err
	}
	return &deadlineConn{Conn: conn}, nil
}

// deadlineConn adds deadlines to a connection tunnelled through an SSH
// channel, which rejects them ("ssh: tcpChan: deadline not supported"), while
// drivers set one to bound the connection setup (lib/pq with connect_timeout).
// When a deadline passes the connection is closed, so blocked reads and writes
// fail; unlike a net.Conn it cannot be used after a timeout.
type deadlineConn struct {
	net.Conn

	mu    sync.Mutex
	read  time.Time
	write time.Time
	timer *time.Timer
}

func (c *deadlineConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read, c.write = t, t
	c.arm()
	return nil
}

func (c *deadlineConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read = t
	c.arm()
	return nil
}

func (c *deadlineConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.write = t
	c.arm()
	return nil
}

// arm schedules closing the connection at the earliest deadline set. The
// caller holds c.mu.
func (c *deadlineConn) arm() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	deadline := c.read
	if deadline.IsZero() || (!c.write.IsZero() && c.write.Before(deadline)) {
		deadline = c.write
	}
	if deadline.IsZero() {
		return
	}
	c.timer = time.AfterFunc(time.Until(deadline), func() { _ = c.Conn.Close() })
}

func (c *deadlineConn) Close() error {
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()
	return c.Conn.Close()
}
