package rtcloud

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const chaveDeTeste = "rtc_teste_0123456789abcdefghij"

func servidorFalso(t *testing.T) *httptest.Server {
	t.Helper()
	atualizando := 1
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corpo, _ := io.ReadAll(r.Body)
		ok := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "response": v})
		}
		erro := func(status int, code, msg string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "error", "code": code, "message": msg})
		}
		if r.Header.Get("Authorization") != chaveDeTeste {
			erro(401, "ACCESS_DENIED", "Chave inválida.")
			return
		}
		switch {
		case r.URL.Path == "/api/v1/apps":
			ok([]map[string]any{{"id": "a1", "name": "bot", "online": true}})
		case r.URL.Path == "/api/v1/apps/a1/files/search":
			ok(map[string]any{"query": r.URL.Query().Get("q"), "total": 1, "files": []any{}})
		case r.URL.Path == "/api/v1/apps/a1" && r.Method == http.MethodDelete:
			var b map[string]string
			_ = json.Unmarshal(corpo, &b)
			if b["confirm"] != "bot" {
				erro(400, "CONFIRMATION_REQUIRED", "Confirme.")
				return
			}
			ok(map[string]any{"deleted": true})
		case r.URL.Path == "/api/v1/apps/a1/commit":
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				erro(400, "BAD_REQUEST", "multipart")
				return
			}
			ok(map[string]any{"ok": true})
		case r.URL.Path == "/api/v1/apps/atualizando/status":
			if atualizando > 0 {
				atualizando--
				w.Header().Set("X-Rtcloud-Atualizando", "1")
				erro(503, "UNAVAILABLE", "A RTCloud está publicando uma atualização.")
				return
			}
			ok(map[string]any{"online": true})
		default:
			erro(404, "NOT_FOUND", "Aplicação não encontrada.")
		}
	}))
}

func clienteDeTeste(t *testing.T, s *httptest.Server) *Client {
	t.Helper()
	c, err := New(chaveDeTeste, WithBaseURL(s.URL+"/api/v1"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEnderecoOficial(t *testing.T) {
	t.Setenv("RTCLOUD_API_URL", "")
	c, err := New(chaveDeTeste)
	if err != nil {
		t.Fatal(err)
	}
	if c.baseURL != "https://api.rtcloud.com.br/v1" {
		t.Fatalf("padrão: %q", c.baseURL)
	}
	for entrada, esperado := range map[string]string{
		"https://rtcloud.com.br/api/v1/":    "https://api.rtcloud.com.br/v1",
		"https://www.rtcloud.com.br/api/v1": "https://api.rtcloud.com.br/v1",
		"http://127.0.0.1:9/api/v1/":        "http://127.0.0.1:9/api/v1",
	} {
		c, _ := New(chaveDeTeste, WithBaseURL(entrada))
		if c.baseURL != esperado {
			t.Fatalf("%s → %q (esperava %q)", entrada, c.baseURL, esperado)
		}
	}
	t.Setenv("RTCLOUD_API_URL", "https://rtcloud.com.br/api/v1")
	if c, _ := New(chaveDeTeste); c.baseURL != DefaultBaseURL {
		t.Fatalf("variável com o endereço antigo: %q", c.baseURL)
	}
}

func TestChaveDoMCPRecusada(t *testing.T) {
	if _, err := New("rtm_abc"); err == nil {
		t.Fatal("esperava erro para chave rtm_")
	}
}

func TestEnvelopeEErro(t *testing.T) {
	s := servidorFalso(t)
	defer s.Close()
	c := clienteDeTeste(t, s)
	ctx := context.Background()

	apps, err := c.Apps.List(ctx)
	if err != nil || len(apps) != 1 || apps[0].Name != "bot" || !apps[0].Online {
		t.Fatalf("lista errada: %+v %v", apps, err)
	}
	_, err = c.Apps.Get(ctx, "nao-existe")
	if !IsNotFound(err) {
		t.Fatalf("esperava 404, veio %v", err)
	}
	var e *Error
	if !errorsAs(err, &e) || e.Code != "NOT_FOUND" {
		t.Fatalf("código errado: %v", err)
	}
}

func TestBuscaExcluirECommit(t *testing.T) {
	s := servidorFalso(t)
	defer s.Close()
	c := clienteDeTeste(t, s)
	ctx := context.Background()

	r, err := c.Files.Search(ctx, "a1", "TOKEN", SearchOptions{Ext: "js"})
	if err != nil || r.Query != "TOKEN" {
		t.Fatalf("busca: %+v %v", r, err)
	}
	if err := c.Apps.Delete(ctx, "a1", "errado"); err == nil {
		t.Fatal("excluir sem o nome exato deveria falhar")
	}
	if err := c.Apps.Delete(ctx, "a1", "bot"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Apps.Commit(ctx, "a1", []byte("PK\x03\x04")); err != nil {
		t.Fatal(err)
	}
}

func TestRepeteNaAtualizacao(t *testing.T) {
	s := servidorFalso(t)
	defer s.Close()
	c := clienteDeTeste(t, s)
	st, err := c.Apps.Status(context.Background(), "atualizando")
	if err != nil || st["online"] != true {
		t.Fatalf("esperava repetir e responder: %v %v", st, err)
	}
}
