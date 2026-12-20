// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/cmds/internal/logto"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const cloudResource = "https://gateway.api.delino.io"

func cloudLogin(ctx context.Context, prompt io.Writer, cfg logto.Config, interval time.Duration) (string, error) {
	if _, err := endpoint(cfg.Endpoint); err != nil || cfg.Validate() != nil {
		return "", errors.New("set DELINO_GATEWAY_LOGTO_ENDPOINT and DELINO_GATEWAY_LOGTO_APP_ID")
	}
	auth, err := cfg.StartDeviceAuthorization(ctx)
	if err != nil {
		return "", errors.New("could not start Logto device authorization")
	}
	if _, err := fmt.Fprintf(prompt, "Open %s and enter the code %s.\n", escaped(auth.VerificationURI), escaped(auth.UserCode)); err != nil {
		return "", err
	}
	token, err := cfg.PollToken(ctx, auth, interval)
	if err != nil || token.RefreshToken == "" {
		return "", errors.New("Logto authorization failed or offline access is unavailable")
	}
	access, err := cfg.Refresh(ctx, token.RefreshToken)
	if err != nil {
		return "", errors.New("could not obtain the Gateway Cloud access token")
	}
	return access.AccessToken, nil
}

func (o options) cloud(ctx context.Context, in io.Reader, out, prompt io.Writer) error {
	usage := errors.New("invalid cloud command or arguments. Run delino-gateway help")
	args := o.args[1:]
	if len(args) == 0 || (o.input != "" && args[0] != "rpc" && args[0] != "publish") {
		return usage
	}
	if args[0] == "login" && len(args) == 1 {
		token, err := cloudLogin(ctx, prompt, logto.Config{Endpoint: os.Getenv("DELINO_GATEWAY_LOGTO_ENDPOINT"), AppID: os.Getenv("DELINO_GATEWAY_LOGTO_APP_ID"), Resource: cloudResource, Scopes: []string{"gateway:manage"}}, 0)
		if err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(out).Encode(map[string]string{"token": token})
		}
		_, err = fmt.Fprintln(out, token)
		return err
	}
	token := os.Getenv("DELINO_GATEWAY_CLOUD_TOKEN")
	if token == "" {
		return errors.New("run cloud login and set DELINO_GATEWAY_CLOUD_TOKEN")
	}
	if args[0] == "rpc" && len(args) == 2 {
		input, err := readInput(o.input, in)
		if err != nil {
			return err
		}
		return o.executeWithToken(ctx, out, args[1], input, token)
	}
	address, err := endpoint(o.url)
	if err != nil {
		return err
	}
	httpClient := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	client := gatewayv1connect.NewCloudServiceClient(httpClient, strings.TrimSuffix(address, executePath))
	switch {
	case args[0] == "register" && len(args) == 2:
		return cloudCall(ctx, o, out, token, &v1.RegisterInstallationRequest{Name: args[1]}, client.RegisterInstallation)
	case args[0] == "list" && len(args) == 1:
		return cloudCall(ctx, o, out, token, &v1.ListInstallationsRequest{}, client.ListInstallations)
	case args[0] == "get" && (len(args) == 2 || len(args) == 3):
		req := &v1.GetInstallationRequest{InstallationId: args[1]}
		if len(args) == 3 {
			req.BeforeUnix, err = strconv.ParseInt(args[2], 10, 64)
			if err != nil || req.BeforeUnix <= 0 {
				return usage
			}
		}
		return cloudCall(ctx, o, out, token, req, client.GetInstallation)
	case args[0] == "publish" && len(args) == 3 && o.input != "":
		version, err := strconv.ParseUint(args[2], 10, 63)
		if err != nil {
			return usage
		}
		policy, err := readInput(o.input, in)
		if err != nil {
			return err
		}
		return cloudCall(ctx, o, out, token, &v1.PublishPolicyRequest{InstallationId: args[1], ExpectedVersion: version, ConfigurationJson: string(policy)}, client.PublishPolicy)
	case args[0] == "rotate" && len(args) == 2:
		return cloudCall(ctx, o, out, token, &v1.RotateInstallationRequest{InstallationId: args[1]}, client.RotateInstallation)
	case args[0] == "revoke" && len(args) == 2:
		return cloudCall(ctx, o, out, token, &v1.RevokeInstallationRequest{InstallationId: args[1]}, client.RevokeInstallation)
	}
	return usage
}

func cloudCall[Req, Res any, P interface {
	*Res
	proto.Message
}](ctx context.Context, o options, out io.Writer, token string, msg *Req, call func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error)) error {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	result, err := call(ctx, req)
	if err != nil {
		return fmt.Errorf("cloud request failed (%s). Check installation state before retrying", connect.CodeOf(err))
	}
	return o.displayMessage(out, P(result.Msg))
}

func (o options) displayMessage(out io.Writer, msg proto.Message) error {
	raw, err := protojson.Marshal(msg)
	if err != nil {
		return errors.New("could not encode Cloud result")
	}
	return o.display(out, raw)
}
