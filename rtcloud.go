// Package rtcloud é a biblioteca oficial da RTCloud para Go.
//
//	rt, err := rtcloud.New(os.Getenv("RTCLOUD_API_KEY"))
//	if err != nil { log.Fatal(err) }
//	apps, err := rt.Apps.List(ctx)
//
// Fala com a API pública (https://api.rtcloud.com.br/v1). A resposta da API vem num envelope
// {"status", "response"}; aqui você recebe só o "response". Erro vira *Error
// com Status (HTTP), Code e a mensagem da API.
//
// Repetições automáticas (as mesmas da CLI):
//   - 503 "em atualização" (a RTCloud publicando uma versão nova): o pedido nem
//     chegou a rodar, então repete — inclusive POST — por até 5 minutos;
//   - 429 em leitura (GET): espera o tempo pedido (até 30 s), no máximo 2 vezes.
//
// Só biblioteca padrão.
package rtcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Version é a versão desta biblioteca.
const Version = "1.1.0"

// DefaultBaseURL é o endereço da API pública. Desde a v1.1.0 (01/12/2026) é
// api.rtcloud.com.br — o endereço antigo saiu de circulação.
const DefaultBaseURL = "https://api.rtcloud.com.br/v1"

// enderecoAntigo é o endereço da API até 30/11/2026 (rtcloud.com.br/api/v1).
var enderecoAntigo = regexp.MustCompile(`(?i)^https?://(www\.)?rtcloud\.com\.br/api/v1/*$`)

// baseOficial troca o endereço antigo pelo oficial e tira a barra do fim.
func baseOficial(u string) string {
	u = strings.TrimSpace(u)
	if u == "" || enderecoAntigo.MatchString(u) {
		return DefaultBaseURL
	}
	return strings.TrimRight(u, "/")
}

const atualizacaoMax = 5 * time.Minute

// M é um objeto JSON solto (as respostas que não têm tipo próprio aqui).
type M = map[string]any

// Error é o erro devolvido pela API (Status 0 = sem resposta).
type Error struct {
	Status  int
	Code    string
	Message string
	Body    string
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return "rtcloud: " + e.Message
	}
	return fmt.Sprintf("rtcloud: %d %s: %s", e.Status, e.Code, e.Message)
}

// Client é o cliente da API. Crie com New.
type Client struct {
	apiKey    string
	baseURL   string
	http      *http.Client
	userAgent string

	Account   *AccountService
	Platform  *PlatformService
	Apps      *AppsService
	Files     *FilesService
	Envs      *EnvsService
	Snapshots *SnapshotsService
	Monitor   *MonitorService
	Network   *NetworkService
	Databases *DatabasesService
}

// Option ajusta o cliente em New.
type Option func(*Client)

// WithBaseURL troca o endereço da API (testes, ambientes próprios).
func WithBaseURL(u string) Option {
	return func(c *Client) { c.baseURL = baseOficial(u) }
}

// WithHTTPClient usa um http.Client próprio.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// WithUserAgent troca o User-Agent dos pedidos.
func WithUserAgent(ua string) Option {
	return func(c *Client) { c.userAgent = ua }
}

// New cria o cliente. Com apiKey vazia, lê RTCLOUD_API_KEY.
func New(apiKey string, opts ...Option) (*Client, error) {
	chave := strings.TrimSpace(apiKey)
	if chave == "" {
		chave = strings.TrimSpace(os.Getenv("RTCLOUD_API_KEY"))
	}
	if chave == "" {
		return nil, &Error{Code: "MISSING_API_KEY", Message: "informe a chave da API ou defina RTCLOUD_API_KEY (painel: menu da conta → Chaves de API)"}
	}
	if strings.HasPrefix(chave, "rtm_") {
		return nil, &Error{Code: "WRONG_KEY_TYPE", Message: "essa é uma chave do servidor MCP (rtm_); a biblioteca usa uma chave da API (rtc_)"}
	}
	c := &Client{
		apiKey:    chave,
		baseURL:   baseOficial(os.Getenv("RTCLOUD_API_URL")),
		http:      &http.Client{Timeout: 60 * time.Second},
		userAgent: "rtcloud-go/" + Version,
	}
	for _, o := range opts {
		o(c)
	}
	c.Account = &AccountService{c}
	c.Platform = &PlatformService{c}
	c.Apps = &AppsService{c}
	c.Files = &FilesService{c}
	c.Envs = &EnvsService{c}
	c.Snapshots = &SnapshotsService{c}
	c.Monitor = &MonitorService{c}
	c.Network = &NetworkService{c}
	c.Databases = &DatabasesService{c}
	return c, nil
}

type envelope struct {
	Status   string          `json:"status"`
	Response json.RawMessage `json:"response"`
	Code     string          `json:"code"`
	Message  string          `json:"message"`
}

// Do faz um pedido cru: path depois de /api/v1 (começando com "/"), body é
// serializado como JSON (nil = sem corpo) e o "response" vai para out (nil = ignora).
func (c *Client) Do(ctx context.Context, method, path string, body any, out any) error {
	var dados []byte
	tipo := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		dados = b
		tipo = "application/json"
	}
	return c.do(ctx, method, path, dados, tipo, out)
}

func (c *Client) do(ctx context.Context, method, path string, corpo []byte, tipo string, out any) error {
	inicio := time.Now()
	repeticoes429 := 0
	tentativa := 0
	for {
		var leitor io.Reader
		if corpo != nil {
			leitor = bytes.NewReader(corpo)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, leitor)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", c.apiKey)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.userAgent)
		if tipo != "" {
			req.Header.Set("Content-Type", tipo)
		}
		res, err := c.http.Do(req)
		if err != nil {
			return &Error{Code: "NETWORK_ERROR", Message: "sem conexão com a RTCloud: " + err.Error()}
		}
		bruto, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil {
			return &Error{Status: res.StatusCode, Code: "NETWORK_ERROR", Message: err.Error()}
		}
		var env envelope
		_ = json.Unmarshal(bruto, &env)

		if res.StatusCode >= 200 && res.StatusCode < 300 {
			if out == nil {
				return nil
			}
			if env.Status == "success" {
				if len(env.Response) == 0 || string(env.Response) == "null" {
					return nil
				}
				return json.Unmarshal(env.Response, out)
			}
			return json.Unmarshal(bruto, out)
		}

		atualizando := res.StatusCode == http.StatusServiceUnavailable &&
			(res.Header.Get("X-Rtcloud-Atualizando") != "" || strings.Contains(strings.ToLower(env.Message), "atualiza"))
		if atualizando && time.Since(inicio) < atualizacaoMax {
			tentativa++
			espera := time.Duration(3*tentativa) * time.Second
			if espera > 15*time.Second {
				espera = 15 * time.Second
			}
			if err := dormir(ctx, espera); err != nil {
				return err
			}
			continue
		}
		if res.StatusCode == http.StatusTooManyRequests && method == http.MethodGet && repeticoes429 < 2 {
			repeticoes429++
			seg, _ := strconv.Atoi(res.Header.Get("Retry-After"))
			if seg < 1 {
				seg = 5
			}
			if seg > 30 {
				seg = 30
			}
			if err := dormir(ctx, time.Duration(seg)*time.Second); err != nil {
				return err
			}
			continue
		}
		code := env.Code
		if code == "" {
			if res.StatusCode >= 500 {
				code = "UNAVAILABLE"
			} else {
				code = "BAD_REQUEST"
			}
		}
		msg := env.Message
		if msg == "" {
			msg = fmt.Sprintf("a API respondeu %d", res.StatusCode)
		}
		return &Error{Status: res.StatusCode, Code: code, Message: msg, Body: string(bruto)}
	}
}

func dormir(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// IsNotFound diz se o erro é um 404 da API.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func id(v string) string { return url.PathEscape(v) }

func consulta(pares ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(pares); i += 2 {
		if pares[i+1] != "" {
			q.Set(pares[i], pares[i+1])
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func sim(b bool) string {
	if b {
		return "1"
	}
	return ""
}

// ── tipos ──────────────────────────────────────────────────────────

// App é uma aplicação.
type App struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Type      string  `json:"type"`
	Language  string  `json:"language"`
	Status    string  `json:"status"`
	Online    bool    `json:"online"`
	RAM       int     `json:"ram"`
	Main      string  `json:"main"`
	Subdomain *string `json:"subdomain"`
	URL       *string `json:"url"`
	Suspended bool    `json:"suspended"`
	Ready     bool    `json:"ready"`
	CreatedAt string  `json:"createdAt"`
	Owner     bool    `json:"owner"`
	Role      string  `json:"role,omitempty"`
	Team      *string `json:"team,omitempty"`
}

// FileItem é um item de pasta.
type FileItem struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size *int64 `json:"size"`
}

// FileList é o conteúdo de uma pasta.
type FileList struct {
	Path  string     `json:"path"`
	Items []FileItem `json:"items"`
}

// FileContent é um arquivo lido.
type FileContent struct {
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

// Edit troca um trecho (Old precisa aparecer uma vez no arquivo).
type Edit struct {
	Old string `json:"old"`
	New string `json:"new"`
}

// SearchResult é o resultado da busca em todos os arquivos.
type SearchResult struct {
	Query string `json:"query"`
	Total int    `json:"total"`
	Files []struct {
		Path    string `json:"path"`
		Matches int    `json:"matches"`
		Lines   []struct {
			Line   int    `json:"line"`
			Column int    `json:"column"`
			Text   string `json:"text"`
		} `json:"lines"`
	} `json:"files"`
	FilesSearched int     `json:"filesSearched"`
	Truncated     bool    `json:"truncated"`
	Notice        *string `json:"notice"`
	TookMs        int     `json:"tookMs"`
}

// SearchOptions refina a busca.
type SearchOptions struct {
	CaseSensitive bool
	WholeWord     bool
	Path          string
	Ext           string
}

// Database é um banco gerenciado.
type Database struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Version   string `json:"version"`
	Online    bool   `json:"online"`
	State     string `json:"state"`
	RAM       int    `json:"ram"`
	CreatedAt string `json:"createdAt"`
}

// Team é uma equipe.
type Team struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Description    *string `json:"description"`
	Role           string  `json:"role"`
	Owner          bool    `json:"owner"`
	OwnerName      *string `json:"ownerName"`
	Members        int     `json:"members"`
	PendingInvites int     `json:"pendingInvites"`
	SharedApps     int     `json:"sharedApps"`
	CreatedAt      string  `json:"createdAt"`
}

// ── serviços ───────────────────────────────────────────────────────

// AccountService é a conta dona da chave.
type AccountService struct{ c *Client }

// Me devolve perfil, plano e uso de memória.
func (s *AccountService) Me(ctx context.Context) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/users/me", nil, &r)
	return r, err
}

// Teams lista as equipes que você criou ou de que participa.
func (s *AccountService) Teams(ctx context.Context) ([]Team, error) {
	var r []Team
	err := s.c.Do(ctx, http.MethodGet, "/teams", nil, &r)
	return r, err
}

// PlatformService é o estado da plataforma.
type PlatformService struct{ c *Client }

// Status devolve o estado da RTCloud.
func (s *PlatformService) Status(ctx context.Context) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/service/status", nil, &r)
	return r, err
}

// AppsService são as aplicações.
type AppsService struct{ c *Client }

// List lista as aplicações da conta e as de equipe.
func (s *AppsService) List(ctx context.Context) ([]App, error) {
	var r []App
	err := s.c.Do(ctx, http.MethodGet, "/apps", nil, &r)
	return r, err
}

// Get devolve uma aplicação (id ou nome exato).
func (s *AppsService) Get(ctx context.Context, app string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app), nil, &r)
	return r, err
}

// Status devolve CPU, memória e estado agora.
func (s *AppsService) Status(ctx context.Context, app string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/status", nil, &r)
	return r, err
}

// Logs devolve as últimas linhas do console.
func (s *AppsService) Logs(ctx context.Context, app string) (string, error) {
	var r struct {
		Logs string `json:"logs"`
	}
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/logs", nil, &r)
	return r.Logs, err
}

func (s *AppsService) energia(ctx context.Context, app, acao string) error {
	return s.c.Do(ctx, http.MethodPost, "/apps/"+id(app)+"/"+acao, nil, nil)
}

// Start liga a aplicação.
func (s *AppsService) Start(ctx context.Context, app string) error {
	return s.energia(ctx, app, "start")
}

// Stop desliga a aplicação.
func (s *AppsService) Stop(ctx context.Context, app string) error { return s.energia(ctx, app, "stop") }

// Restart reinicia a aplicação.
func (s *AppsService) Restart(ctx context.Context, app string) error {
	return s.energia(ctx, app, "restart")
}

// Commit publica uma versão nova a partir dos bytes de um .zip.
func (s *AppsService) Commit(ctx context.Context, app string, zip []byte) (M, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	parte, err := w.CreateFormFile("file", "projeto.zip")
	if err != nil {
		return nil, err
	}
	if _, err := parte.Write(zip); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	var r M
	err = s.c.do(ctx, http.MethodPost, "/apps/"+id(app)+"/commit", buf.Bytes(), w.FormDataContentType(), &r)
	return r, err
}

// Delete exclui de vez; confirm precisa ser o nome exato da aplicação.
func (s *AppsService) Delete(ctx context.Context, app, confirm string) error {
	return s.c.Do(ctx, http.MethodDelete, "/apps/"+id(app), M{"confirm": confirm}, nil)
}

// FilesService são os arquivos de uma aplicação.
type FilesService struct{ c *Client }

// List lista uma pasta ("" = raiz).
func (s *FilesService) List(ctx context.Context, app, path string) (*FileList, error) {
	var r FileList
	return &r, s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/files"+consulta("path", path), nil, &r)
}

// Read lê um arquivo de texto.
func (s *FilesService) Read(ctx context.Context, app, path string) (*FileContent, error) {
	var r FileContent
	return &r, s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/files/content"+consulta("path", path), nil, &r)
}

// Write cria ou substitui um arquivo (até 1 MB).
func (s *FilesService) Write(ctx context.Context, app, path, content string) error {
	return s.c.Do(ctx, http.MethodPut, "/apps/"+id(app)+"/files", M{"path": path, "content": content}, nil)
}

// Edit troca trechos do arquivo; se algum falhar, nada é gravado.
func (s *FilesService) Edit(ctx context.Context, app, path string, edits []Edit) error {
	return s.c.Do(ctx, http.MethodPatch, "/apps/"+id(app)+"/files", M{"path": path, "edits": edits}, nil)
}

// Move renomeia ou move um arquivo ou pasta.
func (s *FilesService) Move(ctx context.Context, app, from, to string) error {
	return s.c.Do(ctx, http.MethodPatch, "/apps/"+id(app)+"/files", M{"from": from, "to": to}, nil)
}

// Delete apaga um arquivo ou pasta.
func (s *FilesService) Delete(ctx context.Context, app, path string) error {
	return s.c.Do(ctx, http.MethodDelete, "/apps/"+id(app)+"/files"+consulta("path", path), nil, nil)
}

// Search busca um texto em todos os arquivos da aplicação.
func (s *FilesService) Search(ctx context.Context, app, q string, o SearchOptions) (*SearchResult, error) {
	var r SearchResult
	caminho := "/apps/" + id(app) + "/files/search" + consulta("q", q, "case", sim(o.CaseSensitive), "word", sim(o.WholeWord), "path", o.Path, "ext", o.Ext)
	return &r, s.c.Do(ctx, http.MethodGet, caminho, nil, &r)
}

// EnvsService são as variáveis de ambiente (a aplicação reinicia para valer).
type EnvsService struct{ c *Client }

// List devolve as variáveis.
func (s *EnvsService) List(ctx context.Context, app string) (map[string]string, error) {
	var r map[string]string
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/envs", nil, &r)
	return r, err
}

// Set grava só as chaves enviadas.
func (s *EnvsService) Set(ctx context.Context, app string, envs map[string]string) error {
	return s.c.Do(ctx, http.MethodPost, "/apps/"+id(app)+"/envs", M{"envs": envs}, nil)
}

// Replace substitui TODAS (as que ficarem de fora são apagadas).
func (s *EnvsService) Replace(ctx context.Context, app string, envs map[string]string) error {
	return s.c.Do(ctx, http.MethodPut, "/apps/"+id(app)+"/envs", M{"envs": envs}, nil)
}

// Remove apaga as chaves listadas.
func (s *EnvsService) Remove(ctx context.Context, app string, keys []string) error {
	return s.c.Do(ctx, http.MethodDelete, "/apps/"+id(app)+"/envs", M{"keys": keys}, nil)
}

// SnapshotsService são as versões guardadas da aplicação.
type SnapshotsService struct{ c *Client }

// List lista os snapshots.
func (s *SnapshotsService) List(ctx context.Context, app string) ([]M, error) {
	var r []M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/snapshots", nil, &r)
	return r, err
}

// Create gera um snapshot agora.
func (s *SnapshotsService) Create(ctx context.Context, app string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodPost, "/apps/"+id(app)+"/snapshots", nil, &r)
	return r, err
}

// Restore volta a aplicação para a versão (acompanhe com RestoreStatus).
func (s *SnapshotsService) Restore(ctx context.Context, app, version string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodPost, "/apps/"+id(app)+"/snapshots/restore", M{"version": version}, &r)
	return r, err
}

// RestoreStatus devolve o andamento da restauração.
func (s *SnapshotsService) RestoreStatus(ctx context.Context, app string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/snapshots/restore", nil, &r)
	return r, err
}

// MonitorService é o monitor do site e o sinal de vida do bot.
type MonitorService struct{ c *Client }

// Get devolve o monitor.
func (s *MonitorService) Get(ctx context.Context, app string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/monitor", nil, &r)
	return r, err
}

// Check testa o site agora.
func (s *MonitorService) Check(ctx context.Context, app string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodPost, "/apps/"+id(app)+"/monitor/check", nil, &r)
	return r, err
}

// NetworkService são os relatórios do site, o cache e o domínio.
type NetworkService struct{ c *Client }

func (s *NetworkService) relatorio(ctx context.Context, app, tipo string, days int) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/network/"+tipo+consulta("days", strconv.Itoa(days)), nil, &r)
	return r, err
}

// Analytics devolve os acessos dos últimos dias.
func (s *NetworkService) Analytics(ctx context.Context, app string, days int) (M, error) {
	return s.relatorio(ctx, app, "analytics", days)
}

// Errors devolve os erros dos últimos dias.
func (s *NetworkService) Errors(ctx context.Context, app string, days int) (M, error) {
	return s.relatorio(ctx, app, "errors", days)
}

// Performance devolve o tempo de resposta dos últimos dias.
func (s *NetworkService) Performance(ctx context.Context, app string, days int) (M, error) {
	return s.relatorio(ctx, app, "performance", days)
}

// PurgeCache limpa o cache do site.
func (s *NetworkService) PurgeCache(ctx context.Context, app string) error {
	return s.c.Do(ctx, http.MethodPost, "/apps/"+id(app)+"/purge-cache", nil, nil)
}

// Domain devolve o domínio próprio e os registros de DNS.
func (s *NetworkService) Domain(ctx context.Context, app string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/domain", nil, &r)
	return r, err
}

// DatabasesService são os bancos gerenciados.
type DatabasesService struct{ c *Client }

// List lista os bancos da conta.
func (s *DatabasesService) List(ctx context.Context) ([]Database, error) {
	var r []Database
	err := s.c.Do(ctx, http.MethodGet, "/databases", nil, &r)
	return r, err
}

// Get devolve um banco (sem senha).
func (s *DatabasesService) Get(ctx context.Context, db string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/databases/"+id(db), nil, &r)
	return r, err
}

func (s *DatabasesService) energia(ctx context.Context, db, acao string) error {
	return s.c.Do(ctx, http.MethodPost, "/databases/"+id(db)+"/"+acao, nil, nil)
}

// Start liga o banco.
func (s *DatabasesService) Start(ctx context.Context, db string) error {
	return s.energia(ctx, db, "start")
}

// Stop desliga o banco.
func (s *DatabasesService) Stop(ctx context.Context, db string) error {
	return s.energia(ctx, db, "stop")
}

// Restart reinicia o banco.
func (s *DatabasesService) Restart(ctx context.Context, db string) error {
	return s.energia(ctx, db, "restart")
}

// Backups lista os backups do banco.
func (s *DatabasesService) Backups(ctx context.Context, db string) ([]M, error) {
	var r []M
	err := s.c.Do(ctx, http.MethodGet, "/databases/"+id(db)+"/backups", nil, &r)
	return r, err
}

// CreateBackup gera um backup agora.
func (s *DatabasesService) CreateBackup(ctx context.Context, db string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodPost, "/databases/"+id(db)+"/backups", nil, &r)
	return r, err
}

// Certificate devolve o .pem do banco (chave de acesso total). Vazio = o banco não usa.
func (s *DatabasesService) Certificate(ctx context.Context, db string) (string, error) {
	var r struct {
		Available   bool    `json:"available"`
		Certificate *string `json:"certificate"`
	}
	if err := s.c.Do(ctx, http.MethodGet, "/databases/"+id(db)+"/certificate", nil, &r); err != nil {
		return "", err
	}
	if r.Certificate == nil {
		return "", nil
	}
	return *r.Certificate, nil
}

// ResetCredentials troca a senha ("password") ou o certificado ("certificate").
func (s *DatabasesService) ResetCredentials(ctx context.Context, db, tipo string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodPost, "/databases/"+id(db)+"/credentials/reset", M{"type": tipo}, &r)
	return r, err
}
