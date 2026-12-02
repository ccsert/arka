// Package gcstest serves the Cloud Storage JSON API operations used by Arka tests.
package gcstest

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Object struct {
	Name    string    `json:"name"`
	Size    int       `json:"size,string"`
	Updated time.Time `json:"updated"`
	Data    []byte    `json:"-"`
}

type Server struct {
	// Set these before serving requests. The listing uses name-based page
	// tokens, which stay valid if the caller deletes objects between pages.
	PageSize     int
	Token        string
	RequireToken bool
	mu           sync.Mutex
	objects      map[string]Object
}

func New() *Server {
	return &Server{PageSize: 2, objects: make(map[string]Object)}
}

func (s *Server) Seed(bucket, name string, data []byte, updated time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[bucket+"/"+name] = Object{Name: name, Size: len(data), Updated: updated, Data: bytes.Clone(data)}
}

func (s *Server) Names(bucket string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for key := range s.objects {
		if name, ok := strings.CutPrefix(key, bucket+"/"); ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.RequireToken && r.Header.Get("Authorization") != "Bearer "+s.Token {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := r.URL.EscapedPath()
	const objectBase = "/storage/v1/b/"
	if tail, ok := strings.CutPrefix(path, "/upload"+objectBase); ok {
		bucket, suffix, found := strings.Cut(tail, "/")
		if found && suffix == "o" && r.Method == http.MethodPost {
			s.insert(w, r, bucket)
			return
		}
	}
	if tail, ok := strings.CutPrefix(path, objectBase); ok {
		bucket, suffix, found := strings.Cut(tail, "/")
		if found && suffix == "o" && r.Method == http.MethodGet {
			s.list(w, r, bucket)
			return
		}
		if found && strings.HasPrefix(suffix, "o/") && !strings.Contains(suffix[2:], "/") {
			// URL.Path already decoded the single encoded object name.
			name := strings.TrimPrefix(r.URL.Path, objectBase+bucket+"/o/")
			s.object(w, r, bucket+"/"+name)
			return
		}
	}
	http.NotFound(w, r)
}

func (s *Server) insert(w http.ResponseWriter, r *http.Request, bucket string) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/related" || r.ContentLength <= 0 ||
		r.URL.Query().Get("uploadType") != "multipart" || r.URL.Query().Get("ifGenerationMatch") != "0" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	meta, err := reader.NextPart()
	var object struct {
		Name string `json:"name"`
		CRC  string `json:"crc32c"`
	}
	if err != nil || json.NewDecoder(meta).Decode(&object) != nil || object.Name == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	part, err := reader.NextPart()
	if err != nil || part.Header.Get("Content-Type") != "application/octet-stream" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	data, err := io.ReadAll(part)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli)))
	if _, err := reader.NextPart(); err != io.EOF || object.CRC != base64.StdEncoding.EncodeToString(crc[:]) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := bucket + "/" + object.Name
	if _, exists := s.objects[key]; exists {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	entry := Object{Name: object.Name, Updated: time.Now().UTC(), Size: len(data), Data: data}
	s.objects[key] = entry
	_ = json.NewEncoder(w).Encode(entry)
}

func (s *Server) list(w http.ResponseWriter, r *http.Request, bucket string) {
	q := r.URL.Query()
	prefix, after := q.Get("prefix"), q.Get("pageToken")
	var page struct {
		Items []Object `json:"items,omitempty"`
		Next  string   `json:"nextPageToken,omitempty"`
	}
	s.mu.Lock()
	for key, entry := range s.objects {
		if name, ok := strings.CutPrefix(key, bucket+"/"); ok && strings.HasPrefix(name, prefix) && name > after {
			page.Items = append(page.Items, entry)
		}
	}
	s.mu.Unlock()
	sort.Slice(page.Items, func(i, j int) bool { return page.Items[i].Name < page.Items[j].Name })
	if size, _ := strconv.Atoi(q.Get("maxResults")); size < s.PageSize {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(page.Items) > s.PageSize {
		page.Items = page.Items[:s.PageSize]
		page.Next = page.Items[len(page.Items)-1].Name
	}
	_ = json.NewEncoder(w).Encode(page)
}

func (s *Server) object(w http.ResponseWriter, r *http.Request, key string) {
	s.mu.Lock()
	entry, exists := s.objects[key]
	if exists && r.Method == http.MethodDelete {
		delete(s.objects, key)
	}
	s.mu.Unlock()
	if !exists {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":404,"errors":[{"reason":"notFound"}]}}`)
		return
	}
	switch r.Method {
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		if r.URL.Query().Get("alt") != "media" {
			_ = json.NewEncoder(w).Encode(entry)
			return
		}
		http.ServeContent(w, r, entry.Name, entry.Updated, bytes.NewReader(entry.Data))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
