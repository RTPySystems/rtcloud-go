package rtcloud

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// gravador responde sempre a mesma coisa e anota o que foi pedido.
func gravador(t *testing.T, resposta string) (*Client, *[]string) {
	t.Helper()
	var pedidos []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corpo, _ := io.ReadAll(r.Body)
		linha := r.Method + " " + r.URL.RequestURI()
		if len(corpo) > 0 {
			var v any
			if json.Unmarshal(corpo, &v) == nil {
				b, _ := json.Marshal(v) // chaves em ordem
				linha += " " + string(b)
			}
		}
		pedidos = append(pedidos, linha)
		_, _ = io.WriteString(w, `{"status":"success","response":`+resposta+`}`)
	}))
	t.Cleanup(s.Close)
	c, err := New(chaveDeTeste, WithBaseURL(s.URL))
	if err != nil {
		t.Fatal(err)
	}
	return c, &pedidos
}

func TestEquipes(t *testing.T) {
	c, pedidos := gravador(t, `{"id":"e1","name":"Loja","apps":[{"id":"a","name":"bot"}],"members":[{"id":"m","email":"ana@exemplo.com","expiresAt":null,"role":"viewer"}],"added":["a"],"failed":[{"id":"z","code":"NOT_FOUND","message":"x"}],"role":"owner"}`)
	ctx := context.Background()
	nome, nao := "Nova", false

	e, err := c.Teams.Get(ctx, "e 1")
	if err != nil || e.Name != "Loja" || len(e.Members) != 1 || e.Members[0].ExpiresAt != nil || e.Apps[0].Name != "bot" {
		t.Fatalf("equipe: %+v %v", e, err)
	}
	r, err := c.Teams.AddApps(ctx, "e1", "a", "z")
	if err != nil || r.Added[0] != "a" || r.Failed[0].Code != "NOT_FOUND" {
		t.Fatalf("itens: %+v %v", r, err)
	}
	passos := []func() error{
		func() error { _, err := c.Teams.Update(ctx, "e1", TeamUpdate{Name: &nome}); return err },
		func() error { _, err := c.Teams.RemoveApps(ctx, "e1", "a"); return err },
		func() error { _, err := c.Teams.AddDatabases(ctx, "e1", "d"); return err },
		func() error { _, err := c.Teams.RemoveDatabases(ctx, "e1", "d"); return err },
		func() error { _, err := c.Teams.Invite(ctx, "e1", TeamInvite{Email: "ana@exemplo.com"}); return err },
		func() error {
			_, err := c.Teams.UpdateMember(ctx, "e1", "ana@exemplo.com", TeamMemberUpdate{NoExpiry: true, Alerts: &nao})
			return err
		},
		func() error {
			_, err := c.Teams.UpdateMember(ctx, "e1", "m-9", TeamMemberUpdate{Role: "admin"})
			return err
		},
		func() error { return c.Teams.RemoveMember(ctx, "e1", "m-9") },
	}
	for i, f := range passos {
		if err := f(); err != nil {
			t.Fatalf("passo %d: %v", i, err)
		}
	}
	esperado := []string{
		`GET /teams/e%201`,
		`POST /teams/e1/apps {"appIds":["a","z"]}`,
		`PATCH /teams/e1 {"name":"Nova"}`,
		`DELETE /teams/e1/apps {"appIds":["a"]}`,
		`POST /teams/e1/databases {"databaseIds":["d"]}`,
		`DELETE /teams/e1/databases {"databaseIds":["d"]}`,
		`POST /teams/e1/members {"email":"ana@exemplo.com"}`,
		`PATCH /teams/e1/members {"alerts":false,"email":"ana@exemplo.com","expiresAt":null}`,
		`PATCH /teams/e1/members {"memberId":"m-9","role":"admin"}`,
		`DELETE /teams/e1/members {"memberId":"m-9"}`,
	}
	for i := range esperado {
		if i >= len(*pedidos) || (*pedidos)[i] != esperado[i] {
			t.Fatalf("pedido %d: %q (esperava %q)", i, (*pedidos)[i], esperado[i])
		}
	}
}

func TestSaida(t *testing.T) {
	c, pedidos := gravador(t, `{"window":{"from":null,"to":"x"},"hosts":[{"host":"discord.com","platform":null,"connections":3,"requestsPerSecond":0.5,"bytesOut":null}],"other":{"hosts":1,"connections":2}}`)
	s, err := c.Network.Outbound(context.Background(), "bot")
	if err != nil || len(s.Hosts) != 1 || s.Hosts[0].Platform != nil || *s.Hosts[0].RequestsPerSecond != 0.5 || s.Other.Hosts != 1 {
		t.Fatalf("saída: %+v %v", s, err)
	}
	if _, err := c.Apps.Metrics(context.Background(), "bot", "7d"); err != nil {
		t.Fatal(err)
	}
	if (*pedidos)[0] != "GET /apps/bot/network/outbound" || (*pedidos)[1] != "GET /apps/bot/metrics?range=7d" {
		t.Fatalf("caminhos: %v", *pedidos)
	}
}

func TestCommitEsperaMaisQueUmPedidoComum(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(w, `{"status":"success","response":{"ok":true}}`)
	}))
	defer s.Close()
	h := &http.Client{Timeout: 40 * time.Millisecond}
	c, _ := New(chaveDeTeste, WithBaseURL(s.URL), WithHTTPClient(h))
	if _, err := c.Apps.Commit(context.Background(), "a", []byte("PK")); err != nil {
		t.Fatalf("o commit caiu no tempo comum: %v", err)
	}
	if _, err := c.Apps.Get(context.Background(), "a"); err == nil {
		t.Fatal("o pedido comum deveria cair no tempo dele")
	}
	if h.Timeout != 40*time.Millisecond {
		t.Fatal("o cliente de quem chamou não pode mudar")
	}
}
