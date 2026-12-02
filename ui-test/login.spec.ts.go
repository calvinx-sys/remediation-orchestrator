// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package uitest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"golang.org/x/oauth2"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/mockoidc"
	authtemplates "github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/templates"
	auth "github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const sessionCookieName = "maestro_session"

type connectorButton struct {
	Name     string
	LoginURL string
}

func init() {
	RegisterAfterEnvStartedSetup("login.spec.ts", func(env *integration.TestEnvironment) {
		mock := mockoidc.New(mockoidc.Config{
			ClientID:     "maestro-test",
			ClientSecret: "test-secret",
			StaticPasswords: map[string]mockoidc.StaticUser{
				"admin": {Password: "password", Email: "admin@example.com", Groups: []string{"admins"}},
			},
			StaticConnectors: []mockoidc.Connector{
				{ID: "okta", Name: "Okta", Type: "oidc"},
			},
		})
		env.T.Cleanup(mock.Close)

		ctx := context.Background()

		validator, err := auth.NewTokenValidator(ctx, mock.IssuerURL(), "maestro-test")
		if err != nil {
			env.T.Fatalf("creating token validator: %v", err)
		}

		oauth2Config := &oauth2.Config{
			ClientID:     "maestro-test",
			ClientSecret: "test-secret",
			Endpoint: oauth2.Endpoint{
				AuthURL:  mock.IssuerURL() + "/auth",
				TokenURL: mock.IssuerURL() + "/token",
			},
			RedirectURL: env.ServerURL + "/auth/callback",
			Scopes:      []string{"openid", "profile", "email", "groups"},
		}

		// CSRF state store: state -> nonce|return_url
		states := map[string]string{}

		cfg := mock.GetConfig()
		env.MaestroMux.HandleFunc("GET /login", loginPageHandler(cfg, env.ServerURL))
		env.MaestroMux.HandleFunc("GET /auth/login", authLoginHandler(oauth2Config, states))
		env.MaestroMux.HandleFunc("POST /auth/login/password", passwordLoginHandler(oauth2Config, mock, states))
		env.MaestroMux.HandleFunc("GET /auth/callback", callbackHandler(oauth2Config, validator, states))
		env.MaestroMux.HandleFunc("GET /auth/success", successHandler(validator))
	})
}

type loginPageData struct {
	Title             string
	ContentLayoutType string
	HideNav           bool
	Connectors        []connectorButton
	HasPasswordDB     bool
	ReturnURL         string
	Error             string
}

func (d loginPageData) PageTitle() string { return d.Title }

func loginPageHandler(cfg mockoidc.Config, serverURL string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		returnURL := r.URL.Query().Get("return_url")
		if returnURL == "" {
			returnURL = "/auth/success"
		}

		var buttons []connectorButton
		for _, c := range cfg.StaticConnectors {
			buttons = append(buttons, connectorButton{
				Name:     c.Name,
				LoginURL: fmt.Sprintf("/auth/login?return_url=%s&connector_id=%s", url.QueryEscape(returnURL), url.QueryEscape(c.ID)),
			})
		}

		hasPasswordDB := len(cfg.StaticPasswords) > 0

		data := loginPageData{
			Title:             "Remediation Orchestrator - Login",
			ContentLayoutType: "None",
			HideNav:           true,
			Connectors:        buttons,
			HasPasswordDB:     hasPasswordDB,
			ReturnURL:         returnURL,
			Error:             r.URL.Query().Get("error"),
		}

		ctx := r.Context()
		if color, ok := map[string]string{"default": "", "orange": "#ff9900", "blue": "#0099ff"}[r.URL.Query().Get("favicon_test_tenant")]; ok {
			tc := *tenant.FromContext(ctx)
			tc.EnvColor = color
			ctx = tenant.NewContext(ctx, &tc)
		}
		htmlutil.RenderTemplate(ctx, authtemplates.FS, "login.html", w, data)
	}
}

func authLoginHandler(oauth2Config *oauth2.Config, states map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		state := randomState(16)
		nonce := randomState(16)
		states[state] = nonce

		returnURL := r.URL.Query().Get("return_url")
		if returnURL != "" {
			states[state] = nonce + "|" + returnURL
		}

		authURL := oauth2Config.AuthCodeURL(state, oauth2.SetAuthURLParam("nonce", nonce))

		if connectorID := r.URL.Query().Get("connector_id"); connectorID != "" {
			authURL += "&connector_id=" + url.QueryEscape(connectorID)
		}

		http.Redirect(w, r, authURL, http.StatusFound)
	}
}

func passwordLoginHandler(oauth2Config *oauth2.Config, mock *mockoidc.Server, states map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		login := r.FormValue("login")
		password := r.FormValue("password")
		returnURL := r.FormValue("return_url")
		if returnURL == "" {
			returnURL = "/auth/success"
		}

		if login == "" || password == "" {
			http.Redirect(w, r, "/login?error="+url.QueryEscape("Username and password are required"), http.StatusFound)
			return
		}

		state := randomState(16)
		nonce := randomState(16)
		states[state] = nonce + "|" + returnURL

		authURL := oauth2Config.AuthCodeURL(state, oauth2.SetAuthURLParam("nonce", nonce)) + "&connector_id=local"

		// Step 1: Hit the auth URL to get a login request ID
		noFollowClient := &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}

		resp, err := noFollowClient.Get(authURL)
		if err != nil {
			http.Redirect(w, r, "/login?error="+url.QueryEscape("Login failed"), http.StatusFound)
			return
		}
		resp.Body.Close()

		loc, err := resp.Location()
		if err != nil {
			http.Redirect(w, r, "/login?error="+url.QueryEscape("Login failed"), http.StatusFound)
			return
		}

		reqID := loc.Query().Get("req")

		// Step 2: POST credentials to mock's login endpoint
		form := url.Values{"req": {reqID}, "login": {login}, "password": {password}}
		resp, err = noFollowClient.PostForm(mock.IssuerURL()+"/login", form)
		if err != nil {
			delete(states, state)
			http.Redirect(w, r, "/login?error="+url.QueryEscape("Login failed"), http.StatusFound)
			return
		}
		resp.Body.Close()

		callbackLoc, err := resp.Location()
		if err != nil || callbackLoc.Query().Get("error") != "" {
			delete(states, state)
			http.Redirect(w, r, "/login?error="+url.QueryEscape("Invalid username or password"), http.StatusFound)
			return
		}

		// Redirect the browser to our callback with the auth code
		// The callback URL from mock points at the oauth2Config.RedirectURL (absolute),
		// so we extract just the path and query to redirect locally.
		http.Redirect(w, r, callbackLoc.RequestURI(), http.StatusFound)
	}
}

func callbackHandler(oauth2Config *oauth2.Config, validator *auth.TokenValidator, states map[string]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		state := r.URL.Query().Get("state")
		stored, ok := states[state]
		if !ok {
			http.Error(w, "invalid state parameter", http.StatusBadRequest)
			return
		}
		delete(states, state)

		returnURL := "/auth/success"
		if parts := strings.SplitN(stored, "|", 2); len(parts) == 2 {
			returnURL = parts[1]
		}

		code := r.URL.Query().Get("code")
		token, err := oauth2Config.Exchange(r.Context(), code)
		if err != nil {
			http.Redirect(w, r, "/login?error=token+exchange+failed", http.StatusFound)
			return
		}

		rawIDToken, ok := token.Extra("id_token").(string)
		if !ok {
			http.Redirect(w, r, "/login?error=no+id_token+in+response", http.StatusFound)
			return
		}

		_, err = validator.ValidateToken(r.Context(), rawIDToken)
		if err != nil {
			http.Redirect(w, r, "/login?error=token+validation+failed", http.StatusFound)
			return
		}

		expiry := time.Now().Add(24 * time.Hour)
		parser := &jwt.Parser{}
		parsed, _, parseErr := parser.ParseUnverified(rawIDToken, jwt.MapClaims{})
		if parseErr == nil {
			if claims, ok := parsed.Claims.(jwt.MapClaims); ok {
				if exp, ok := claims["exp"].(float64); ok {
					expiry = time.Unix(int64(exp), 0)
				}
			}
		}

		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    rawIDToken,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			Expires:  expiry,
		})

		http.Redirect(w, r, returnURL, http.StatusFound)
	}
}

func successHandler(validator *auth.TokenValidator) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}

		claims, err := validator.ValidateToken(r.Context(), cookie.Value)
		if err != nil {
			http.Redirect(w, r, "/login?error=session+expired", http.StatusFound)
			return
		}

		claimsJSON, _ := json.MarshalIndent(claims, "", "  ")

		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!DOCTYPE html>
<html><head><title>Auth Success</title><link rel="icon" href="data:,"></head><body>
<h1>Authenticated</h1>
<pre>%s</pre>
</body></html>`, claimsJSON)
	}
}

func randomState(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
