// SPDX-License-Identifier: FSL-1.1-ALv2

package consolefixture

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/delinoio/mono/go/uuidv7"
)

func Serve(env map[string]string, provision func(id, user string) map[string]string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /users", func(w http.ResponseWriter, req *http.Request) {
		id, err := uuidv7.NewString()
		if err != nil {
			http.Error(w, "create fixture user", http.StatusInternalServerError)
			return
		}
		user := "e2e-user-" + id
		fields := provision(id, user)
		fields["userId"] = user
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(fields)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"env": env, "users": server.URL + "/users"}); err != nil {
		return err
	}
	_, err := io.Copy(io.Discard, os.Stdin)
	return err
}
