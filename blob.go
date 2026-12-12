package rtcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// envioSimples é o maior arquivo que vai num pedido só; acima disso, em partes.
const envioSimples = 32 << 20

const tentativasPorParte = 5

// esperaDaParte é a pausa antes de mandar uma parte de novo.
var esperaDaParte = 2 * time.Second

// BlobFile é um arquivo no Blob Storage.
type BlobFile struct {
	ID string `json:"id"`
	// Name é o nome com a extensão.
	Name string `json:"name"`
	// Path é a pasta e o nome: fotos/logo.png.
	Path    string  `json:"path"`
	Folder  string  `json:"folder"`
	Size    int64   `json:"size"`
	Type    *string `json:"type"`
	Private bool    `json:"private"`
	// URL é o endereço público (nil no arquivo privado).
	URL          *string           `json:"url"`
	ExpiresAt    *string           `json:"expiresAt"`
	CacheControl *string           `json:"cacheControl"`
	Disposition  *string           `json:"disposition"`
	Metadata     map[string]string `json:"metadata"`
	SHA256       *string           `json:"sha256"`
	// Shares são os links de compartilhamento ativos.
	Shares    int     `json:"shares"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt *string `json:"updatedAt"`
	// Replaced diz que o envio trocou um arquivo de mesmo nome.
	Replaced bool `json:"replaced"`
}

// BlobPage é uma página da lista. Next vazio = acabou.
type BlobPage struct {
	Objects []BlobFile `json:"objects"`
	Total   int        `json:"total"`
	Next    string     `json:"next"`
}

// BlobListOptions filtra a lista.
type BlobListOptions struct {
	Folder string
	Search string
	// Limit vai de 1 a 1000 (0 = 100).
	Limit  int
	Cursor string
}

// BlobDay são os downloads por link de um dia.
type BlobDay struct {
	Day   string `json:"day"`
	Count int64  `json:"count"`
	Bytes int64  `json:"bytes"`
}

// BlobStats é o uso do Blob.
type BlobStats struct {
	// Available diz se a conta pode enviar agora.
	Available bool `json:"available"`
	Plan      struct {
		Included int64 `json:"included"`
	} `json:"plan"`
	Usage struct {
		Objects   int   `json:"objects"`
		Private   int   `json:"private"`
		Storage   int64 `json:"storage"`
		Reserved  int64 `json:"reserved"`
		Remaining int64 `json:"remaining"`
	} `json:"usage"`
	// Downloads são os downloads por link: arquivo público baixado pelo endereço dele nunca conta.
	Downloads struct {
		BlobDay
		// Paused diz que o limite do dia acabou; os links voltam em ResetsAt.
		Paused   bool      `json:"paused"`
		ResetsAt string    `json:"resetsAt"`
		Daily    []BlobDay `json:"daily"`
	} `json:"downloads"`
	Shares struct {
		Active int `json:"active"`
	} `json:"shares"`
}

// BlobUpload são as opções de um envio.
type BlobUpload struct {
	// Name guarda com outro nome, sem a extensão.
	Name   string `json:"name,omitempty"`
	Folder string `json:"folder,omitempty"`
	// Private: nil = público, ou o que a regra da pasta disser.
	Private        *bool `json:"private,omitempty"`
	ExpiresInHours int   `json:"expiresInHours,omitempty"`
	// Overwrite: nil = true, troca um arquivo público de mesmo nome.
	Overwrite    *bool `json:"overwrite,omitempty"`
	RandomSuffix bool  `json:"randomSuffix,omitempty"`
	// Type é o tipo MIME (vazio = pelo nome do arquivo).
	Type         string            `json:"-"`
	CacheControl string            `json:"-"`
	Disposition  string            `json:"-"`
	Metadata     map[string]string `json:"-"`
	// OnProgress recebe os bytes enviados e o total.
	OnProgress func(sent, total int64) `json:"-"`
}

// BlobUpdate diz o que mudar num arquivo: campo nil fica como está.
type BlobUpdate struct {
	Private        *bool             `json:"private,omitempty"`
	ExpiresInHours *int              `json:"expiresInHours,omitempty"`
	CacheControl   *string           `json:"cacheControl,omitempty"`
	Disposition    *string           `json:"disposition,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

// BlobDest é o destino de uma cópia: campo vazio ou nil fica igual ao original.
type BlobDest struct {
	Name      string  `json:"name,omitempty"`
	Folder    *string `json:"folder,omitempty"`
	Private   *bool   `json:"private,omitempty"`
	Overwrite bool    `json:"overwrite,omitempty"`
}

// BlobLink é um link de download temporário.
type BlobLink struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
}

// BlobShare é um link de compartilhamento.
type BlobShare struct {
	Code         string `json:"code"`
	URL          string `json:"url"`
	ObjectID     string `json:"objectId"`
	File         string `json:"file"`
	Folder       string `json:"folder"`
	ExpiresAt    string `json:"expiresAt"`
	MaxDownloads *int   `json:"maxDownloads"`
	Downloads    int    `json:"downloads"`
	Password     bool   `json:"password"`
	Active       bool   `json:"active"`
	// State é active, expired, exhausted, revoked ou unavailable.
	State     string `json:"state"`
	CreatedAt string `json:"createdAt"`
}

// BlobShareOptions são as opções de um link de compartilhamento.
type BlobShareOptions struct {
	// Seconds vai até 2592000, 30 dias (0 = 1 dia).
	Seconds      int    `json:"seconds,omitempty"`
	MaxDownloads int    `json:"maxDownloads,omitempty"`
	Password     string `json:"password,omitempty"`
}

// BlobRule é a regra de uma pasta.
type BlobRule struct {
	Folder          string   `json:"folder"`
	Private         *bool    `json:"private,omitempty"`
	ExpiresInHours  *int     `json:"expiresInHours,omitempty"`
	CacheControl    *string  `json:"cacheControl,omitempty"`
	MaxBytes        *int64   `json:"maxBytes,omitempty"`
	Extensions      []string `json:"extensions,omitempty"`
	DeleteAfterDays *int     `json:"deleteAfterDays,omitempty"`
	UpdatedAt       string   `json:"updatedAt,omitempty"`
}

// BlobService é o Blob Storage: os seus arquivos.
type BlobService struct {
	c *Client
	// Shares são os links de compartilhamento.
	Shares *BlobSharesService
	// Rules são as regras de pasta.
	Rules *BlobRulesService
}

func novoBlob(c *Client) *BlobService {
	return &BlobService{c: c, Shares: &BlobSharesService{c}, Rules: &BlobRulesService{c}}
}

// lento é o cliente com tempo para enviar um arquivo.
func (c *Client) lento() *Client {
	h := *c.http
	if h.Timeout > 0 && h.Timeout < tempoDoCommit {
		h.Timeout = tempoDoCommit
	}
	copia := *c
	copia.http = &h
	return &copia
}

// Stats devolve o espaço usado e os downloads por link, hoje e em cada dia do mês.
func (s *BlobService) Stats(ctx context.Context) (*BlobStats, error) {
	var r BlobStats
	if err := s.c.Do(ctx, http.MethodGet, "/blob/stats", nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// List devolve uma página de arquivos, do mais novo ao mais antigo.
func (s *BlobService) List(ctx context.Context, o BlobListOptions) (*BlobPage, error) {
	limite := ""
	if o.Limit > 0 {
		limite = strconv.Itoa(o.Limit)
	}
	var r BlobPage
	q := consulta("folder", o.Folder, "search", o.Search, "limit", limite, "cursor", o.Cursor)
	if err := s.c.Do(ctx, http.MethodGet, "/blob/objects"+q, nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// All devolve todos os arquivos, passando por todas as páginas.
func (s *BlobService) All(ctx context.Context, o BlobListOptions) ([]BlobFile, error) {
	if o.Limit == 0 {
		o.Limit = 1000
	}
	var tudo []BlobFile
	for {
		p, err := s.List(ctx, o)
		if err != nil {
			return nil, err
		}
		tudo = append(tudo, p.Objects...)
		if p.Next == "" {
			return tudo, nil
		}
		o.Cursor = p.Next
	}
}

func (s *BlobService) objeto(ctx context.Context, metodo, caminho string, corpo any) (*BlobFile, error) {
	var r BlobFile
	if err := s.c.Do(ctx, metodo, caminho, corpo, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Get devolve um arquivo.
func (s *BlobService) Get(ctx context.Context, object string) (*BlobFile, error) {
	return s.objeto(ctx, http.MethodGet, "/blob/objects/"+id(object), nil)
}

// Update muda a visibilidade, a expiração, o cache, a abertura ou os metadados.
func (s *BlobService) Update(ctx context.Context, object string, u BlobUpdate) (*BlobFile, error) {
	return s.objeto(ctx, http.MethodPatch, "/blob/objects/"+id(object), u)
}

// Link gera um link de download que vale de 1 minuto a 24 horas, mesmo para arquivo privado.
func (s *BlobService) Link(ctx context.Context, object string, vale time.Duration) (*BlobLink, error) {
	var r BlobLink
	if err := s.c.Do(ctx, http.MethodPost, "/blob/objects/"+id(object)+"/link", M{"seconds": int(vale / time.Second)}, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Copy copia o arquivo no servidor, sem baixar.
func (s *BlobService) Copy(ctx context.Context, object string, d BlobDest) (*BlobFile, error) {
	return s.objeto(ctx, http.MethodPost, "/blob/objects/"+id(object)+"/copy", d)
}

// Move move ou renomeia o arquivo.
func (s *BlobService) Move(ctx context.Context, object string, d BlobDest) (*BlobFile, error) {
	return s.objeto(ctx, http.MethodPost, "/blob/objects/"+id(object)+"/copy", struct {
		BlobDest
		Move bool `json:"move"`
	}{d, true})
}

// Delete apaga o arquivo de vez: não há lixeira.
func (s *BlobService) Delete(ctx context.Context, object string) error {
	return s.c.Do(ctx, http.MethodDelete, "/blob/objects/"+id(object), nil, nil)
}

// DeleteMany apaga até 100 arquivos e devolve os ids apagados e, por id, o motivo dos que falharam.
func (s *BlobService) DeleteMany(ctx context.Context, objects ...string) (deleted []string, failed map[string]string, err error) {
	var r struct {
		Deleted []string `json:"deleted"`
		Failed  []struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		} `json:"failed"`
	}
	if err = s.c.Do(ctx, http.MethodDelete, "/blob/objects", M{"ids": objects}, &r); err != nil {
		return nil, nil, err
	}
	failed = map[string]string{}
	for _, f := range r.Failed {
		failed[f.ID] = f.Message
	}
	return r.Deleted, failed, nil
}

// UploadFile envia um arquivo do disco, sem carregar tudo na memória.
func (s *BlobService) UploadFile(ctx context.Context, caminho string, o BlobUpload) (*BlobFile, error) {
	f, err := os.Open(caminho)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return s.Upload(ctx, filepath.Base(caminho), f, st.Size(), o)
}

// UploadBytes envia um arquivo que já está na memória.
func (s *BlobService) UploadBytes(ctx context.Context, filename string, dados []byte, o BlobUpload) (*BlobFile, error) {
	return s.Upload(ctx, filename, bytes.NewReader(dados), int64(len(dados)), o)
}

// Upload envia um arquivo de até 10 GB; acima de 32 MB vai em partes, sozinho.
func (s *BlobService) Upload(ctx context.Context, filename string, r io.ReaderAt, size int64, o BlobUpload) (*BlobFile, error) {
	if o.Type == "" {
		o.Type = mime.TypeByExtension(filepath.Ext(filename))
	}
	if size <= envioSimples {
		return s.inteiro(ctx, filename, r, size, o)
	}
	return s.emPartes(ctx, filename, r, size, o)
}

func (s *BlobService) inteiro(ctx context.Context, filename string, r io.ReaderAt, size int64, o BlobUpload) (*BlobFile, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	campos := map[string]string{"name": o.Name, "folder": o.Folder, "cacheControl": o.CacheControl, "disposition": o.Disposition}
	if o.Private != nil {
		campos["private"] = strconv.FormatBool(*o.Private)
	}
	if o.Overwrite != nil {
		campos["overwrite"] = strconv.FormatBool(*o.Overwrite)
	}
	if o.RandomSuffix {
		campos["randomSuffix"] = "true"
	}
	if o.ExpiresInHours > 0 {
		campos["expiresInHours"] = strconv.Itoa(o.ExpiresInHours)
	}
	if len(o.Metadata) > 0 {
		b, err := json.Marshal(o.Metadata)
		if err != nil {
			return nil, err
		}
		campos["metadata"] = string(b)
	}
	for k, v := range campos {
		if v == "" {
			continue
		}
		if err := w.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	tipo := o.Type
	if tipo == "" {
		tipo = "application/octet-stream"
	}
	cab := textproto.MIMEHeader{}
	nome := strings.NewReplacer(`"`, "_", "\r", "_", "\n", "_").Replace(filename)
	cab.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, nome))
	cab.Set("Content-Type", tipo)
	parte, err := w.CreatePart(cab)
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(parte, io.NewSectionReader(r, 0, size)); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	var f BlobFile
	if err := s.c.lento().do(ctx, http.MethodPost, "/blob/objects", buf.Bytes(), w.FormDataContentType(), &f); err != nil {
		return nil, err
	}
	if o.OnProgress != nil {
		o.OnProgress(size, size)
	}
	return &f, nil
}

func (s *BlobService) emPartes(ctx context.Context, filename string, r io.ReaderAt, size int64, o BlobUpload) (_ *BlobFile, err error) {
	pedido := struct {
		BlobUpload
		File string `json:"file"`
		Size int64  `json:"size"`
		Mime string `json:"type,omitempty"`
	}{o, filename, size, o.Type}
	var envio struct {
		ID       string `json:"id"`
		PartSize int64  `json:"partSize"`
		Parts    int    `json:"parts"`
	}
	if err := s.c.Do(ctx, http.MethodPost, "/blob/uploads", pedido, &envio); err != nil {
		return nil, err
	}
	caminho := "/blob/uploads/" + id(envio.ID)
	pronto := false
	defer func() {
		if pronto {
			return
		}
		/* um envio aberto segura espaço do plano: desiste dele, mesmo com o ctx cancelado */
		limpar, fim := context.WithTimeout(context.Background(), 15*time.Second)
		defer fim()
		_ = s.c.Do(limpar, http.MethodDelete, caminho, nil, nil)
	}()

	lento := s.c.lento()
	dados := make([]byte, envio.PartSize)
	var enviados int64
	for parte := 1; parte <= envio.Parts; parte++ {
		n := min(envio.PartSize, size-enviados)
		if _, err := r.ReadAt(dados[:n], enviados); err != nil && !(errors.Is(err, io.EOF) && enviados+n == size) {
			return nil, fmt.Errorf("rtcloud: lendo %s: %w", filename, err)
		}
		for tentativa := 1; ; tentativa++ {
			err := lento.do(ctx, http.MethodPut, caminho+"?part="+strconv.Itoa(parte), dados[:n], "application/octet-stream", nil)
			if err == nil {
				break
			}
			if ctx.Err() != nil || tentativa >= tentativasPorParte || !passageiro(err) {
				return nil, err
			}
			if err := dormir(ctx, time.Duration(tentativa)*esperaDaParte); err != nil {
				return nil, err
			}
		}
		enviados += n
		if o.OnProgress != nil {
			o.OnProgress(enviados, size)
		}
	}
	var f BlobFile
	if err := lento.do(ctx, http.MethodPost, caminho, nil, "", &f); err != nil {
		return nil, err
	}
	pronto = true

	/* estes três não existem no envio em partes: entram depois */
	u := BlobUpdate{Metadata: o.Metadata}
	if o.CacheControl != "" {
		u.CacheControl = &o.CacheControl
	}
	if o.Disposition != "" {
		u.Disposition = &o.Disposition
	}
	if u.CacheControl == nil && u.Disposition == nil && len(u.Metadata) == 0 {
		return &f, nil
	}
	return s.Update(ctx, f.ID, u)
}

// passageiro diz se vale tentar de novo.
func passageiro(err error) bool {
	var e *Error
	if !errors.As(err, &e) {
		return false
	}
	return e.Status == 0 || e.Status == http.StatusRequestTimeout || e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// BlobSharesService são os links de compartilhamento.
type BlobSharesService struct{ c *Client }

// List lista os links.
func (s *BlobSharesService) List(ctx context.Context) ([]BlobShare, error) {
	var r []BlobShare
	err := s.c.Do(ctx, http.MethodGet, "/blob/shares", nil, &r)
	return r, err
}

// Create cria um link de até 30 dias, com limite de downloads e senha.
func (s *BlobSharesService) Create(ctx context.Context, object string, o BlobShareOptions) (*BlobShare, error) {
	var r BlobShare
	err := s.c.Do(ctx, http.MethodPost, "/blob/shares", struct {
		BlobShareOptions
		ObjectID string `json:"objectId"`
	}{o, object}, &r)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Revoke cancela um link: ele para na hora.
func (s *BlobSharesService) Revoke(ctx context.Context, code string) error {
	return s.c.Do(ctx, http.MethodDelete, "/blob/shares/"+id(code), nil, nil)
}

// BlobRulesService são as regras de pasta.
type BlobRulesService struct{ c *Client }

// List lista as regras.
func (s *BlobRulesService) List(ctx context.Context) ([]BlobRule, error) {
	var r struct {
		Rules []BlobRule `json:"rules"`
	}
	err := s.c.Do(ctx, http.MethodGet, "/blob/rules", nil, &r)
	return r.Rules, err
}

// Set cria ou troca a regra inteira de uma pasta.
func (s *BlobRulesService) Set(ctx context.Context, regra BlobRule) (*BlobRule, error) {
	regra.UpdatedAt = ""
	var r BlobRule
	if err := s.c.Do(ctx, http.MethodPut, "/blob/rules", regra, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Delete tira a regra de uma pasta; os arquivos ficam como estão.
func (s *BlobRulesService) Delete(ctx context.Context, folder string) error {
	return s.c.Do(ctx, http.MethodDelete, "/blob/rules", M{"folder": folder}, nil)
}
