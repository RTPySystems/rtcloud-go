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
const Version = "1.2.0"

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

// tempoDoCommit é o mínimo de espera para enviar e aplicar um pacote.
const tempoDoCommit = 10 * time.Minute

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
	Teams     *TeamsService
	Blob      *BlobService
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
	c.Teams = &TeamsService{c}
	c.Blob = novoBlob(c)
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

// HasCode diz se o erro é da API e tem este código: OBJECT_BUSY, RATE_LIMIT…
func HasCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// Bool devolve um ponteiro, para os campos opcionais: Private: rtcloud.Bool(true).
func Bool(v bool) *bool { return &v }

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
	Icon           string  `json:"icon"`
	Color          string  `json:"color"`
	AccessUntil    *string `json:"accessUntil"`
	CreatedAt      string  `json:"createdAt"`
}

// TeamMember é uma pessoa da equipe.
type TeamMember struct {
	ID    string  `json:"id"`
	Email string  `json:"email"`
	Name  *string `json:"name"`
	// Role é owner, admin, developer, operator ou viewer.
	Role  string `json:"role"`
	Owner bool   `json:"owner"`
	// Status é active, ou pending enquanto o convite não foi aceito.
	Status string `json:"status"`
	// ExpiresAt é quando o acesso acaba sozinho (nil = sem prazo).
	ExpiresAt    *string `json:"expiresAt"`
	Alerts       bool    `json:"alerts"`
	LastAccessAt *string `json:"lastAccessAt"`
	CreatedAt    string  `json:"createdAt"`
}

// TeamItem é uma aplicação, um projeto ou um banco da equipe.
type TeamItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TeamDetail é a equipe inteira: quem faz parte e o que ela alcança.
type TeamDetail struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description *string      `json:"description"`
	Icon        string       `json:"icon"`
	Color       string       `json:"color"`
	Role        string       `json:"role"`
	Owner       bool         `json:"owner"`
	OwnerName   *string      `json:"ownerName"`
	AccessUntil *string      `json:"accessUntil"`
	Apps        []TeamItem   `json:"apps"`
	Projects    []TeamItem   `json:"projects"`
	Databases   []TeamItem   `json:"databases"`
	Members     []TeamMember `json:"members"`
	CreatedAt   string       `json:"createdAt"`
}

// TeamUpdate diz o que mudar na equipe: campo nil fica como está.
type TeamUpdate struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Icon        *string `json:"icon,omitempty"`
	Color       *string `json:"color,omitempty"`
}

// TeamInvite é um convite. Role vazio = viewer; ExpiresAt vazio = sem prazo.
type TeamInvite struct {
	Email string `json:"email"`
	Role  string `json:"role,omitempty"`
	// ExpiresAt é "AAAA-MM-DD" (até o fim do dia em Brasília) ou uma data ISO.
	ExpiresAt string `json:"expiresAt,omitempty"`
	Alerts    bool   `json:"alerts,omitempty"`
}

// TeamMemberUpdate diz o que mudar numa pessoa: campo vazio ou nil fica como está.
type TeamMemberUpdate struct {
	Role      string
	ExpiresAt string
	// NoExpiry tira o prazo do acesso.
	NoExpiry bool
	Alerts   *bool
}

// TeamItemsResult é o resultado de pôr ou tirar itens da equipe.
type TeamItemsResult struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Failed  []struct {
		ID      string `json:"id"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"failed"`
	Apps      []TeamItem `json:"apps"`
	Projects  []TeamItem `json:"projects"`
	Databases []TeamItem `json:"databases"`
}

// OutboundHost é um destino com quem a aplicação se conectou.
type OutboundHost struct {
	Host              string   `json:"host"`
	Platform          *string  `json:"platform"`
	Source            *string  `json:"source"`
	Protocol          *string  `json:"protocol"`
	Connections       int64    `json:"connections"`
	RequestsPerSecond *float64 `json:"requestsPerSecond"`
	BytesOut          *int64   `json:"bytesOut"`
	FirstSeen         *string  `json:"firstSeen"`
	LastSeen          *string  `json:"lastSeen"`
	// Approx diz que o número é uma estimativa.
	Approx bool `json:"approx"`
}

// Outbound são as conexões de saída dos últimos 15 minutos.
type Outbound struct {
	Window struct {
		From *string `json:"from"`
		To   *string `json:"to"`
	} `json:"window"`
	Hosts []OutboundHost `json:"hosts"`
	Other struct {
		Hosts       int   `json:"hosts"`
		Connections int64 `json:"connections"`
	} `json:"other"`
	ConnectionsPerMinute []struct {
		At    string `json:"at"`
		Count int64  `json:"count"`
	} `json:"connectionsPerMinute"`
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

// StatusAll devolve o estado de todas as aplicações de uma vez.
func (s *AppsService) StatusAll(ctx context.Context) ([]M, error) {
	var r []M
	err := s.c.Do(ctx, http.MethodGet, "/apps/status", nil, &r)
	return r, err
}

// Metrics devolve o histórico de CPU e memória ("24h" ou "7d"; vazio = 24h).
func (s *AppsService) Metrics(ctx context.Context, app, periodo string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/metrics"+consulta("range", periodo), nil, &r)
	return r, err
}

// Deployments lista as publicações da aplicação.
func (s *AppsService) Deployments(ctx context.Context, app string) ([]M, error) {
	var r []M
	err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/deployments", nil, &r)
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
	/* um pacote grande passa do tempo de um pedido comum */
	err = s.c.lento().do(ctx, http.MethodPost, "/apps/"+id(app)+"/commit", buf.Bytes(), w.FormDataContentType(), &r)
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

// Outbound devolve com quem a aplicação se conectou nos últimos 15 minutos.
func (s *NetworkService) Outbound(ctx context.Context, app string) (*Outbound, error) {
	var r Outbound
	if err := s.c.Do(ctx, http.MethodGet, "/apps/"+id(app)+"/network/outbound", nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Domain devolve o domínio próprio e os registros de DNS, cada um com o que falta nele.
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

// Metrics devolve as métricas de um banco.
func (s *DatabasesService) Metrics(ctx context.Context, db string) (M, error) {
	var r M
	err := s.c.Do(ctx, http.MethodGet, "/databases/"+id(db)+"/metrics", nil, &r)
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

// TeamsService são as equipes. Criar e excluir uma equipe é só no painel.
type TeamsService struct{ c *Client }

// List lista as equipes que você criou ou de que participa.
func (s *TeamsService) List(ctx context.Context) ([]Team, error) { return s.c.Account.Teams(ctx) }

func (s *TeamsService) pedir(ctx context.Context, metodo, caminho string, corpo, out any) error {
	return s.c.Do(ctx, metodo, "/teams/"+caminho, corpo, out)
}

// Get devolve a equipe: quem faz parte e o que ela alcança.
func (s *TeamsService) Get(ctx context.Context, team string) (*TeamDetail, error) {
	var r TeamDetail
	if err := s.pedir(ctx, http.MethodGet, id(team), nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Update muda o nome, a descrição, o ícone ou a cor (só o dono).
func (s *TeamsService) Update(ctx context.Context, team string, u TeamUpdate) (*TeamDetail, error) {
	var r TeamDetail
	if err := s.pedir(ctx, http.MethodPatch, id(team), u, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func (s *TeamsService) itens(ctx context.Context, metodo, team, rota, campo string, ids []string) (*TeamItemsResult, error) {
	var r TeamItemsResult
	if err := s.pedir(ctx, metodo, id(team)+"/"+rota, M{campo: ids}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// AddApps põe aplicações na equipe, até 20 por pedido (só o dono).
func (s *TeamsService) AddApps(ctx context.Context, team string, appIDs ...string) (*TeamItemsResult, error) {
	return s.itens(ctx, http.MethodPost, team, "apps", "appIds", appIDs)
}

// RemoveApps tira aplicações da equipe.
func (s *TeamsService) RemoveApps(ctx context.Context, team string, appIDs ...string) (*TeamItemsResult, error) {
	return s.itens(ctx, http.MethodDelete, team, "apps", "appIds", appIDs)
}

// AddDatabases põe bancos na equipe, até 20 por pedido (só o dono).
func (s *TeamsService) AddDatabases(ctx context.Context, team string, databaseIDs ...string) (*TeamItemsResult, error) {
	return s.itens(ctx, http.MethodPost, team, "databases", "databaseIds", databaseIDs)
}

// RemoveDatabases tira bancos da equipe.
func (s *TeamsService) RemoveDatabases(ctx context.Context, team string, databaseIDs ...string) (*TeamItemsResult, error) {
	return s.itens(ctx, http.MethodDelete, team, "databases", "databaseIds", databaseIDs)
}

// Invite convida uma pessoa para a equipe.
func (s *TeamsService) Invite(ctx context.Context, team string, convite TeamInvite) (*TeamMember, error) {
	var r TeamMember
	if err := s.pedir(ctx, http.MethodPost, id(team)+"/members", convite, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// membro acha a pessoa pelo e-mail ou pelo id.
func membro(quem string) M {
	quem = strings.TrimSpace(quem)
	if strings.Contains(quem, "@") {
		return M{"email": quem}
	}
	return M{"memberId": quem}
}

// UpdateMember muda o papel, o prazo ou os alertas de uma pessoa (e-mail ou id).
func (s *TeamsService) UpdateMember(ctx context.Context, team, quem string, u TeamMemberUpdate) (*TeamMember, error) {
	corpo := membro(quem)
	if u.Role != "" {
		corpo["role"] = u.Role
	}
	if u.NoExpiry {
		corpo["expiresAt"] = nil
	} else if u.ExpiresAt != "" {
		corpo["expiresAt"] = u.ExpiresAt
	}
	if u.Alerts != nil {
		corpo["alerts"] = *u.Alerts
	}
	var r TeamMember
	if err := s.pedir(ctx, http.MethodPatch, id(team)+"/members", corpo, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// RemoveMember tira uma pessoa da equipe (e-mail ou id): o acesso acaba na hora.
func (s *TeamsService) RemoveMember(ctx context.Context, team, quem string) error {
	return s.pedir(ctx, http.MethodDelete, id(team)+"/members", membro(quem), nil)
}
