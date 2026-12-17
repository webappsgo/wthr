package util

import (
	"bufio"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFormatRemoteSyslogBuildsRFC5424Message(t *testing.T) {
	settings := syslogSettings{appName: "wthr", facility: "user"}
	entry := syslogEvent{kind: "error", level: "error", time: time.Date(2025, 1, 2, 3, 4, 5, 6, time.UTC), message: "failed\nvalue"}
	got := formatRemoteSyslog(settings, "weather.example", 42, entry)
	wantPrefix := "<11>1 2025-01-02T03:04:05.000000006Z weather.example wthr 42 ERROR [wthr@32473 category=\"error\" level=\"error\"] "
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("formatRemoteSyslog() = %q, want prefix %q", got, wantPrefix)
	}
	if !strings.HasSuffix(got, "failed value") {
		t.Fatalf("formatRemoteSyslog() did not normalize message line break: %q", got)
	}
}

func TestSyslogTLSVerificationDefaultsOnAndCanBeDisabled(t *testing.T) {
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("log:\n  syslog:\n    enabled: true\n    transport: tls\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", configDir)
	settings, err := readSyslogSettings()
	if err != nil {
		t.Fatalf("readSyslogSettings() error = %v", err)
	}
	if !settings.tlsVerifyPeer {
		t.Fatal("syslog TLS peer verification must default to enabled")
	}
	verified, err := buildSyslogTLSConfig(syslogSettings{address: "logs.example.test:6514", tlsVerifyPeer: true}, t.TempDir())
	if err != nil {
		t.Fatalf("build verified TLS config: %v", err)
	}
	if verified.InsecureSkipVerify {
		t.Fatal("peer verification was disabled by default")
	}
	unverified, err := buildSyslogTLSConfig(syslogSettings{address: "logs.example.test:6514", tlsVerifyPeer: false}, t.TempDir())
	if err != nil {
		t.Fatalf("build explicitly unverified TLS config: %v", err)
	}
	if !unverified.InsecureSkipVerify {
		t.Fatal("explicit tls_verify_peer=false was not honored")
	}
}

func TestFormatRemoteSyslogEscapesStructuredData(t *testing.T) {
	got := escapeSyslogSD(`quote" slash\ close]`)
	want := `quote\" slash\\ close\]`
	if got != want {
		t.Fatalf("escapeSyslogSD() = %q, want %q", got, want)
	}
}

func TestSyslogNetworkAddressUsesTransportPorts(t *testing.T) {
	tests := []struct {
		transport string
		address   string
		want      string
	}{
		{"udp", "logs.example.test", "logs.example.test:514"},
		{"tcp", "logs.example.test", "logs.example.test:514"},
		{"tls", "logs.example.test", "logs.example.test:6514"},
		{"tls", "logs.example.test:16014", "logs.example.test:16014"},
	}
	for _, test := range tests {
		address, network, err := syslogNetworkAddress(test.address, test.transport)
		if err != nil {
			t.Fatalf("syslogNetworkAddress(%q, %q): %v", test.address, test.transport, err)
		}
		wantNetwork := test.transport
		if wantNetwork == "tls" {
			wantNetwork = "tcp"
		}
		if address != test.want || network != wantNetwork {
			t.Errorf("syslogNetworkAddress(%q, %q) = %q, %q; want %q, %q", test.address, test.transport, address, network, test.want, wantNetwork)
		}
	}
}

func TestRedactSyslogMessageMasksCredentialFields(t *testing.T) {
	got := redactSyslogMessage(`Authorization: Bearer abc123 password="example"`)
	if strings.Contains(got, "abc123") || strings.Contains(got, "example") {
		t.Fatalf("redactSyslogMessage() leaked a credential: %q", got)
	}
	if !strings.Contains(got, "xxxxx") {
		t.Fatalf("redactSyslogMessage() did not mark redacted values: %q", got)
	}
}

func TestRemoteSyslogSinkSendsOneUDPDatagram(t *testing.T) {
	listener, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket() error = %v", err)
	}
	defer func() { _ = listener.Close() }()
	sink := &remoteSyslogSink{
		settings: syslogSettings{address: listener.LocalAddr().String(), transport: "udp", appName: "wthr", facility: "user"},
		hostname: "localhost",
	}
	entry := syslogEvent{kind: "server", level: "info", message: "ready", time: time.Now()}
	if err := sink.send(entry); err != nil {
		t.Fatalf("send() error = %v", err)
	}
	if err := listener.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	buffer := make([]byte, 2048)
	n, _, err := listener.ReadFrom(buffer)
	if err != nil {
		t.Fatalf("ReadFrom() error = %v", err)
	}
	if got := string(buffer[:n]); !strings.HasSuffix(got, " ready") || !strings.HasPrefix(got, "<14>1 ") {
		t.Fatalf("UDP syslog datagram = %q, want RFC 5424 event", got)
	}
}

func TestRemoteSyslogSinkUsesOctetCountedTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	defer func() { _ = listener.Close() }()
	result := make(chan string, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			result <- "accept error: " + acceptErr.Error()
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		prefix, readErr := reader.ReadString(' ')
		if readErr != nil {
			result <- "prefix error: " + readErr.Error()
			return
		}
		size, parseErr := strconv.Atoi(strings.TrimSpace(prefix))
		if parseErr != nil {
			result <- "length error: " + parseErr.Error()
			return
		}
		frame := make([]byte, size)
		if _, readErr := io.ReadFull(reader, frame); readErr != nil {
			result <- "frame error: " + readErr.Error()
			return
		}
		result <- string(frame)
	}()
	sink := &remoteSyslogSink{
		settings: syslogSettings{address: listener.Addr().String(), transport: "tcp", appName: "wthr", facility: "user"},
		hostname: "localhost",
	}
	if err := sink.send(syslogEvent{kind: "server", level: "info", message: "ready", time: time.Now()}); err != nil {
		t.Fatalf("send() error = %v", err)
	}
	select {
	case got := <-result:
		if strings.Contains(got, " error:") || !strings.HasSuffix(got, " ready") {
			t.Fatalf("TCP syslog frame = %q, want RFC 5424 event", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for TCP syslog frame")
	}
}
