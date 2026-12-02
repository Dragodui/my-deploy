package deploysvc

import (
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/dragodui/my-deploy/internal/shared/models"
)

type TemplateClient struct {
	baseURL string
	http    *http.Client
}

func NewTemplateClient(baseURL string) *TemplateClient {
	return &TemplateClient{
		baseURL: baseURL,
		http:    &http.Client{Timeout: 10 * time.Second},
	}
}

func (c *TemplateClient) Get(id string) (*models.AppTemplate, bool) {
	resp, err := c.http.Get(c.baseURL + "/internal/templates/" + url.PathEscape(id))
	if err != nil {
		log.Printf("[ERROR] template lookup %q: %v", id, err)
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}

	var template models.AppTemplate
	if err := json.NewDecoder(resp.Body).Decode(&template); err != nil || template.Image == "" {
		return nil, false
	}

	return &template, true
}
