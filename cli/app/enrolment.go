package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// joinToken prints a token, alone so that a script can use it.
func joinToken(ctx context.Context, args []string, env Env) error {
	flags := newFlags("join-token")
	cluster := flags.String("cluster", "", "cluster of the gateways that use this token")
	lifetime := lifetimeFlag(flags)
	if err := parse(flags, args, env, 1, 1); err != nil {
		return err
	}
	wanted := struct {
		Name      string     `json:"name"`
		Cluster   string     `json:"cluster,omitempty"`
		ExpiresAt *time.Time `json:"expires_at,omitempty"`
	}{Name: flags.Arg(0), Cluster: *cluster}
	if *cluster != "" {
		wanted.ExpiresAt = new(time.Now().Add(time.Duration(*lifetime)))
	}
	body, _ := json.Marshal(wanted) // strings and a date always encode
	content, err := callAdmin(ctx, env, call{http.MethodPost, "/v1/join-tokens", "application/json", body})
	if err != nil {
		return err
	}
	var created struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(content, &created); err != nil {
		return err
	}
	_, err = fmt.Fprintln(env.Stdout, created.Token)
	return err
}

func removeGateway(ctx context.Context, args []string, env Env) error {
	flags := newFlags("remove-gateway")
	if err := parse(flags, args, env, 1, 1); err != nil {
		return err
	}
	if _, err := callAdmin(ctx, env, call{method: http.MethodDelete, path: "/v1/data-planes/" + url.PathEscape(flags.Arg(0))}); err != nil {
		return err
	}
	_, err := fmt.Fprintf(env.Stdout, "%s is removed\n", flags.Arg(0))
	return err
}
