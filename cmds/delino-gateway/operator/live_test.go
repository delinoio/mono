// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	gateway "github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/jackc/pgx/v5"
)

// runAs makes the test binary act as the command or as a hosted gateway, so
// that tests can use separate processes.
const (
	runAs         = "DELINO_GATEWAY_TEST_RUN_AS"
	runAsCommand  = "command"
	runAsManaged  = "managed"
	managedToken  = "token-of-a-cloud-person"
	managedPerson = "cloud-person"
)

// runOther reports whether this process acts as something else than the tests.
func runOther() bool {
	switch os.Getenv(runAs) {
	case runAsCommand:
		Main(version)
	case runAsManaged:
		panic(serveManaged())
	default:
		return false
	}
	return true
}

type managedServer struct {
	engine *gateway.Managed
	member identity.DirectoryMember
}

func (s managedServer) Execute(ctx context.Context, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	if req.Header().Get("Authorization") != "Bearer "+managedToken {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("sign in"))
	}
	return s.engine.ExecuteMember(ctx, s.member, "", req)
}

// serveManaged embeds the engine as Gateway Cloud does.
func serveManaged() error {
	engine, err := gateway.OpenManaged(context.Background(), os.Getenv("DATABASE_URL"), make([]byte, 32), func(string) bool { return true })
	if err != nil {
		return err
	}
	member := identity.DirectoryMember{Subject: managedPerson, Membership: "member", Organization: "org", Role: identity.Admin}
	if _, err := engine.ExecuteMember(context.Background(), member, "", connect.NewRequest(&v1.ExecuteRequest{Action: "team.create", InputJson: `{"Name":"Studio","Organization":"org"}`})); err != nil {
		return err
	}
	go engine.RunWorkers(context.Background())
	mux := http.NewServeMux()
	mux.Handle(gatewayv1connect.NewManagementServiceHandler(managedServer{engine, member}))
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) {
		engine.InferMember(w, r, func(owner identity.DirectoryMember) (bool, error) {
			return owner.Membership == member.Membership && owner.Organization == member.Organization && owner.Subject == member.Subject, nil
		})
	})
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	listener, err := net.Listen("tcp", os.Getenv("ADDR"))
	if err != nil {
		return err
	}
	// The message and field that `serve` logs, which liveGateway reads.
	slog.Info("gateway started", "address", listener.Addr().String())
	return http.Serve(listener, mux)
}

// self runs the test binary as a separate process without network access to a
// provider.
func self(ctx context.Context, mode string, env []string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, os.Args[0], args...)
	command.Env = append(os.Environ(), runAs+"="+mode, "HTTPS_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost")
	command.Env = append(command.Env, env...)
	return command
}

var startedPattern = regexp.MustCompile(`gateway started\D*(127\.0\.0\.1:\d+)\D`)

// serverLog keeps the output of a gateway process and reports the address
// that the gateway logs when it listens.
type serverLog struct {
	mu       sync.Mutex
	text     bytes.Buffer
	started  chan string
	reported bool
}

func (l *serverLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text.Write(p)
	if !l.reported {
		if match := startedPattern.FindSubmatch(l.text.Bytes()); match != nil {
			l.reported = true
			l.started <- string(match[1])
		}
	}
	return len(p), nil
}

func (l *serverLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// liveGateway starts a gateway with its own schema and signs in. The variables
// of the caller then select it, as in a shell.
func liveGateway(t *testing.T, kind login.Kind) *manager {
	t.Helper()
	database := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	conn, err := pgx.Connect(t.Context(), database)
	if err != nil {
		t.Fatal(err)
	}
	schema := "cli_" + strings.ToLower(strings.NewReplacer("/", "_", "-", "_").Replace(t.Name())) + "_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := conn.Exec(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		if err != nil {
			t.Error(err)
		}
		_ = conn.Close(context.Background())
	})
	separator := "?"
	if strings.Contains(database, "?") {
		separator = "&"
	}
	env := []string{"DATABASE_URL=" + database + separator + "search_path=" + schema, "MASTER_KEY=" + base64.StdEncoding.EncodeToString(make([]byte, 32)), "ADDR=127.0.0.1:0", "DELINO_GATEWAY_PASSWORD=a test password"}
	mode, args := runAsManaged, []string(nil)
	if kind == login.Installation {
		out, err := self(t.Context(), runAsCommand, env, "bootstrap", "owner@example.test", "--json").Output()
		if err != nil {
			t.Fatal(err)
		}
		var session struct{ Token, Workspace string }
		if json.Unmarshal(out, &session) != nil {
			t.Fatal("no session")
		}
		t.Setenv("DELINO_GATEWAY_TOKEN", session.Token)
		t.Setenv("DELINO_GATEWAY_WORKSPACE", session.Workspace)
		mode, args = runAsCommand, []string{"serve"}
	} else {
		t.Setenv("DELINO_GATEWAY_CLOUD_TOKEN", managedToken)
	}
	server := self(t.Context(), mode, env, args...)
	log := &serverLog{started: make(chan string, 1)}
	server.Stderr, server.Stdout = log, log
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_ = server.Wait()
	}()
	t.Cleanup(func() {
		_ = server.Process.Kill()
		<-exited
		if text := log.String(); strings.Contains(text, vendorKey) {
			t.Error("the gateway logged the provider key")
		} else if t.Failed() {
			t.Log("gateway log:\n" + text)
		}
	})
	// The gateway chooses its port and reports it. A port that the test chose
	// and released could belong to another test before the gateway bound it.
	var url string
	select {
	case address := <-log.started:
		url = "http://" + address
	case <-exited:
		t.Fatal("the gateway exited before it started")
	case <-time.After(20 * time.Second):
		t.Fatal("the gateway did not start")
	}
	t.Setenv("DELINO_GATEWAY_URL", url)
	return options{flags: login.Request{Kind: kind, URL: url}}.manager(false)
}

const (
	vendorKey   = "sk-good-provider-key"
	vendorModel = "small-1"
)

// vendor imitates an OpenAI-compatible provider that checks its key.
func vendor(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+vendorKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/models" {
			_, _ = io.WriteString(w, `{"data":[{"id":"`+vendorModel+`","context_length":8000,"pricing":{"prompt":"0.000001","completion":"0.000002"}}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"1","object":"chat.completion","model":"`+vendorModel+`","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func must(t *testing.T, m *manager, action string, input, result any) {
	t.Helper()
	if err := m.Call(t.Context(), action, input, result); err != nil {
		t.Fatalf("%s: %v", action, err)
	}
}
