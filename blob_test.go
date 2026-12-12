package rtcloud

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBlobRotas(t *testing.T) {
	c, pedidos := gravador(t, `{"id":"i1","objects":[{"id":"a","size":2048,"url":null}],"next":null,"deleted":["a"],"failed":[{"id":"z","message":"nada"}],"downloads":{"day":"2026-12-11","count":4,"daily":[{"day":"2026-12-10","count":6}]},"rules":[{"folder":"tmp","deleteAfterDays":7}],"url":"https://x"}`)
	ctx := context.Background()

	st, err := c.Blob.Stats(ctx)
	if err != nil || st.Downloads.Count != 4 || st.Downloads.Daily[0].Count != 6 {
		t.Fatalf("stats: %+v %v", st, err)
	}
	tudo, err := c.Blob.All(ctx, BlobListOptions{Folder: "fotos"})
	if err != nil || len(tudo) != 1 || tudo[0].URL != nil {
		t.Fatalf("all: %+v %v", tudo, err)
	}
	deleted, failed, err := c.Blob.DeleteMany(ctx, "a", "z")
	if err != nil || deleted[0] != "a" || failed["z"] != "nada" {
		t.Fatalf("delete: %v %v %v", deleted, failed, err)
	}
	dias, raiz := 7, ""
	passos := []func() error{
		func() error { _, err := c.Blob.Get(ctx, "i 1"); return err },
		func() error { _, err := c.Blob.Update(ctx, "i1", BlobUpdate{Private: Bool(false)}); return err },
		func() error { _, err := c.Blob.Link(ctx, "i1", time.Minute); return err },
		func() error { _, err := c.Blob.Copy(ctx, "i1", BlobDest{Folder: &raiz}); return err },
		func() error { _, err := c.Blob.Move(ctx, "i1", BlobDest{Name: "novo"}); return err },
		func() error { return c.Blob.Delete(ctx, "i1") },
		func() error { return c.Blob.Shares.Revoke(ctx, "cod") },
		func() error { _, err := c.Blob.Rules.List(ctx); return err },
		func() error {
			_, err := c.Blob.Rules.Set(ctx, BlobRule{Folder: "tmp", DeleteAfterDays: &dias, UpdatedAt: "x"})
			return err
		},
		func() error { return c.Blob.Rules.Delete(ctx, "tmp") },
		func() error { _, err := c.Databases.Metrics(ctx, "db"); return err },
	}
	for i, f := range passos {
		if err := f(); err != nil {
			t.Fatalf("passo %d: %v", i, err)
		}
	}
	querido := []string{
		`GET /blob/stats`,
		`GET /blob/objects?folder=fotos&limit=1000`,
		`DELETE /blob/objects {"ids":["a","z"]}`,
		`GET /blob/objects/i%201`,
		`PATCH /blob/objects/i1 {"private":false}`,
		`POST /blob/objects/i1/link {"seconds":60}`,
		`POST /blob/objects/i1/copy {"folder":""}`,
		`POST /blob/objects/i1/copy {"move":true,"name":"novo"}`,
		`DELETE /blob/objects/i1`,
		`DELETE /blob/shares/cod`,
		`GET /blob/rules`,
		`PUT /blob/rules {"deleteAfterDays":7,"folder":"tmp"}`,
		`DELETE /blob/rules {"folder":"tmp"}`,
		`GET /databases/db/metrics`,
	}
	if strings.Join(*pedidos, "\n") != strings.Join(querido, "\n") {
		t.Fatalf("pedidos:\n%s", strings.Join(*pedidos, "\n"))
	}
}

func TestBlobLinks(t *testing.T) {
	c, pedidos := gravador(t, `{"code":"cod","url":"https://x","downloads":2,"maxDownloads":3,"password":true,"active":true,"state":"active"}`)
	l, err := c.Blob.Shares.Create(context.Background(), "i1", BlobShareOptions{MaxDownloads: 3, Password: "x"})
	if err != nil || l.Code != "cod" || l.Downloads != 2 || *l.MaxDownloads != 3 || !l.Password {
		t.Fatalf("%+v %v", l, err)
	}
	if (*pedidos)[0] != `POST /blob/shares {"maxDownloads":3,"objectId":"i1","password":"x"}` {
		t.Fatal(*pedidos)
	}
}

// blobFalso recebe envios; falhar diz quantas vezes a parte 2 falha, e com qual status.
type blobFalso struct {
	partes  map[string][]byte
	form    []byte
	pedidos []string
	falhar  int
	status  int
}

func (b *blobFalso) cliente(t *testing.T) *Client {
	t.Helper()
	b.partes = map[string][]byte{}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		corpo, _ := io.ReadAll(r.Body)
		b.pedidos = append(b.pedidos, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.Method == http.MethodPut:
			if r.URL.Query().Get("part") == "2" && b.falhar > 0 {
				b.falhar--
				w.WriteHeader(b.status)
				_, _ = io.WriteString(w, `{"status":"error","code":"X","message":"falhou"}`)
				return
			}
			b.partes[r.URL.Query().Get("part")] = corpo
		case r.URL.Path == "/blob/objects":
			b.form = corpo
		case r.URL.Path == "/blob/uploads":
			b.form = corpo
			_, _ = io.WriteString(w, `{"status":"success","response":{"id":"env","partSize":16777216,"parts":3}}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"success","response":{"id":"novo","path":"x"}}`)
	}))
	t.Cleanup(s.Close)
	esperaDaParte = time.Millisecond
	c, err := New(chaveDeTeste, WithBaseURL(s.URL))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBlobEnvioSimples(t *testing.T) {
	var b blobFalso
	c := b.cliente(t)
	f, err := c.Blob.UploadBytes(context.Background(), "a\".png", make([]byte, 600), BlobUpload{Folder: "fotos", Private: Bool(true), Type: "image/png"})
	if err != nil || f.ID != "novo" {
		t.Fatalf("%+v %v", f, err)
	}
	for _, x := range []string{"name=\"folder\"\r\n\r\nfotos", "name=\"private\"\r\n\r\ntrue", `filename="a_.png"`, "Content-Type: image/png"} {
		if !strings.Contains(string(b.form), x) {
			t.Fatalf("faltou %q", x)
		}
	}
}

func TestBlobEnvioEmPartes(t *testing.T) {
	b := blobFalso{falhar: 1, status: 503}
	c := b.cliente(t)
	dados := make([]byte, 33<<20)
	copy(dados, "COMECO")
	copy(dados[len(dados)-3:], "FIM")
	var ultimo int64
	f, err := c.Blob.UploadBytes(context.Background(), "g.bin", dados, BlobUpload{Disposition: "attachment", OnProgress: func(n, _ int64) { ultimo = n }})
	if err != nil || f.ID != "novo" || ultimo != int64(len(dados)) {
		t.Fatalf("%+v %d %v", f, ultimo, err)
	}
	if !bytes.Equal(bytes.Join([][]byte{b.partes["1"], b.partes["2"], b.partes["3"]}, nil), dados) {
		t.Fatal("os bytes chegaram diferentes")
	}
	if b.pedidos[len(b.pedidos)-1] != "PATCH /blob/objects/novo" {
		t.Fatal(b.pedidos)
	}
}

func TestBlobEnvioRecusado(t *testing.T) {
	b := blobFalso{falhar: 9, status: 400}
	c := b.cliente(t)
	_, err := c.Blob.UploadBytes(context.Background(), "g.bin", make([]byte, 33<<20), BlobUpload{})
	if !HasCode(err, "X") {
		t.Fatal(err)
	}
	if b.pedidos[len(b.pedidos)-1] != "DELETE /blob/uploads/env" {
		t.Fatal(b.pedidos)
	}
}
