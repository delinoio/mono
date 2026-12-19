// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	v1 "github.com/delinoio/gateway/protos/delino-gateway/v1"
	"github.com/delinoio/gateway/servers/delino-gateway/catalog"
	"github.com/delinoio/gateway/servers/delino-gateway/native"
	"google.golang.org/protobuf/proto"
)

func (c candidate) name(arch string) string {
	return "delino-gateway-" + c.Version + "-linux-" + arch + ".tar.gz"
}
func (c candidate) tag(arch string) string { return "delino-gateway:" + c.Version + "-" + arch }
func (c candidate) sums() string {
	var sums strings.Builder
	for _, arch := range platforms {
		fmt.Fprintf(&sums, "%s  %s\n", c.Archives[c.name(arch)], c.name(arch))
	}
	return sums.String()
}

func inspect(out, rev string) (candidate, error) {
	var c candidate
	data, err := os.ReadFile(filepath.Join(out, "candidate.json"))
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	if c.Revision != rev || !versionPattern.MatchString(c.Version) || len(c.Archives) != len(platforms) {
		return c, errors.New("wrong candidate revision, version or archive count")
	}
	for _, arch := range platforms {
		name := c.name(arch)
		actual, err := checksum(filepath.Join(out, name))
		if err != nil {
			return c, err
		}
		if actual != c.Archives[name] {
			return c, fmt.Errorf("archive checksum mismatch for %s", name)
		}
	}
	sums, err := os.ReadFile(filepath.Join(out, "SHA256SUMS"))
	if err != nil || string(sums) != c.sums() {
		return c, errors.New("invalid checksum manifest")
	}
	return c, nil
}

func imageIDs(c candidate) (map[string]string, error) {
	ids := map[string]string{}
	for _, arch := range platforms {
		id, err := command("", "", "docker", "image", "inspect", "--format", "{{.Id}}", c.tag(arch))
		if err != nil {
			return nil, err
		}
		ids[c.tag(arch)] = strings.TrimSpace(string(id))
	}
	return ids, nil
}

func images(c candidate, out string) error {
	context, err := os.MkdirTemp("", "delino-gateway-image-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(context)
	for _, arch := range platforms {
		archive := filepath.Join(context, "delino-gateway.tar.gz")
		b, err := os.ReadFile(filepath.Join(out, c.name(arch)))
		if err != nil {
			return err
		}
		if err = os.WriteFile(archive, b, 0644); err != nil {
			return err
		}
		if _, err = command("", "", "docker", "build", "--platform", "linux/"+arch, "-f", "packaging/delino-gateway/Dockerfile", "--build-arg", "VERSION="+c.Version, "--build-arg", "REVISION="+c.Revision, "-t", c.tag(arch), context); err != nil {
			return err
		}
		reply, err := command("", "", "docker", "run", "--pull=never", "--rm", "--network=none", "--platform", "linux/"+arch, c.tag(arch), "version", "--json")
		if err != nil {
			return err
		}
		var result struct{ Version string }
		if err = json.Unmarshal(reply, &result); err != nil || result.Version != c.Version {
			return fmt.Errorf("image version mismatch for %s", arch)
		}
		slog.Info("image version smoke passed", "image", c.tag(arch))
	}
	ids, err := imageIDs(c)
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(out, "evidence-template.json"), template(c, ids))
}

type check struct {
	Command, Result, Observation string
}

type evidence struct {
	Candidate                          candidate
	Images                             map[string]string
	Checks                             map[string]check
	Workload, Environment              string
	P95Milliseconds, RequestsPerSecond float64
	ConcurrentRequests                 int
	Unperformed                        []string
}

func template(c candidate, images map[string]string) evidence {
	e := evidence{Candidate: c, Images: images, Checks: map[string]check{}, Unperformed: []string{}}
	for _, key := range strings.Fields("unit postgres-replicas restart sdk cli isolation privacy accessibility recovery upgrade rollback hybrid-peer load management operations secret-stores notices schema-pins sdk-pins release-notes") {
		e.Checks[key] = check{}
	}
	for _, arch := range platforms {
		e.Checks["native-archive/"+arch] = check{}
		e.Checks["native-image/"+arch] = check{}
	}
	for _, p := range catalog.Search("") {
		e.Checks["preset/"+p.ID] = check{}
	}
	for _, op := range native.Operations() {
		e.Checks["operation/"+op] = check{}
	}
	for _, op := range []string{"GET /livez", "GET /readyz", "GET /metrics", "GET /status"} {
		e.Checks["operation/"+op] = check{}
	}
	actions := v1.ManagementAction(0).Descriptor().Values()
	for i := 0; i < actions.Len(); i++ {
		action := actions.Get(i)
		if action.Number() == 0 {
			continue
		}
		spec := proto.GetExtension(action.Options(), v1.E_ActionSpec).(*v1.ActionSpec)
		if spec.GetName() == "" {
			panic("missing management action name")
		}
		e.Checks["management/"+spec.Name] = check{}
	}
	methods := v1.File_protos_delino_gateway_v1_hybrid_proto.Services().ByName("HybridService").Methods()
	for i := 0; i < methods.Len(); i++ {
		e.Checks["hybrid/"+string(methods.Get(i).Name())] = check{}
	}
	for _, store := range []string{"infisical", "vault", "aws", "google", "azure"} {
		e.Checks["secret-store/"+store] = check{}
	}
	for _, api := range strings.Fields("chat responses response-input-tokens models embeddings messages message-count-tokens gemini images image-edits speech transcriptions realtime files batches video rerank moderation ocr search") {
		e.Checks["contract/"+api] = check{}
	}
	for _, family := range strings.Fields("openai-text anthropic gemini images audio realtime files batches video rerank moderation ocr search") {
		e.Checks["live/"+family] = check{}
	}
	return e
}

func (e evidence) validate(expected evidence) error {
	if e.Candidate.Version != expected.Candidate.Version || e.Candidate.Revision != expected.Candidate.Revision || !maps.Equal(e.Candidate.Archives, expected.Candidate.Archives) || !maps.Equal(e.Images, expected.Images) {
		return errors.New("results belong to different source, archives or images")
	}
	if len(e.Unperformed) != 0 {
		return errors.New("unperformed release checks remain")
	}
	if len(e.Checks) != len(expected.Checks) {
		return errors.New("wrong evidence inventory")
	}
	for _, key := range slices.Sorted(maps.Keys(expected.Checks)) {
		v := e.Checks[key]
		if v.Result != "pass" || strings.TrimSpace(v.Command) == "" || strings.TrimSpace(v.Observation) == "" {
			return fmt.Errorf("missing or failed check %s", key)
		}
	}
	if strings.TrimSpace(e.Workload) == "" || strings.TrimSpace(e.Environment) == "" || e.P95Milliseconds <= 0 || e.RequestsPerSecond <= 0 || e.ConcurrentRequests <= 0 {
		return errors.New("missing load measurements or context")
	}
	return nil
}

func verify(c candidate, file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var e evidence
	if err = json.Unmarshal(data, &e); err != nil {
		return err
	}
	ids, err := imageIDs(c)
	if err != nil {
		return err
	}
	if err = e.validate(template(c, ids)); err != nil {
		return err
	}
	slog.Info("evidence inventory complete; review observations before publication", "revision", c.Revision, "version", c.Version)
	return nil
}
