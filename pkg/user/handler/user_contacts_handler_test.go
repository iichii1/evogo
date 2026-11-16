package user_handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	instance_service "github.com/evolution-foundation/evolution-go/pkg/instance/service"
	auth_middleware "github.com/evolution-foundation/evolution-go/pkg/middleware"
	user_service "github.com/evolution-foundation/evolution-go/pkg/user/service"
	"github.com/gin-gonic/gin"
)

type contactAuthInstances struct {
	instance_service.InstanceService
	instances map[string]*instance_model.Instance
}

func (s contactAuthInstances) GetInstanceByToken(token string) (*instance_model.Instance, error) {
	if instance := s.instances[token]; instance != nil {
		return instance, nil
	}
	return nil, errors.New("unknown token")
}

type contactUserService struct {
	user_service.UserService
	calls    []string
	failWith error
}

func (s *contactUserService) AddContact(_ context.Context, _ user_service.AddContactRequest,
	instance *instance_model.Instance) (user_service.ContactSaveStatus, error) {
	s.calls = append(s.calls, instance.Id)
	return user_service.ContactSaved, s.failWith
}

func TestAddContactAuthenticatesInstanceAndKeepsErrorsPrivate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := &contactUserService{}
	auth := auth_middleware.NewMiddleware(&config.Config{}, contactAuthInstances{instances: map[string]*instance_model.Instance{
		"fixture-a": {Id: "instance-a"}, "fixture-b": {Id: "instance-b"},
	}})
	router := gin.New()
	router.POST("/user/contacts", auth.Auth, (&userHandler{userService: s}).AddContact)
	post := func(token, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/user/contacts", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("apikey", token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}

	const valid = `{"number":"5511000000001","name":"Pessoa de teste","instanceId":"instance-b"}`
	if r := post("", valid); r.Code != http.StatusUnauthorized {
		t.Fatal("empty token reached the operation")
	}
	if r := post("unknown", valid); r.Code != http.StatusUnauthorized {
		t.Fatal("invalid token reached the operation")
	}
	if r := post("fixture-a", `{"number":[],"name":"Pessoa de teste"}`); r.Code != http.StatusBadRequest {
		t.Fatal("invalid JSON reached the operation")
	}
	if r := post("fixture-a", `{"number":"5511000000001","name":"`+strings.Repeat("a", 2048)+`"}`); r.Code != http.StatusBadRequest {
		t.Fatal("oversized input reached the operation")
	}
	if len(s.calls) != 0 {
		t.Fatal("rejected inputs called the contact service")
	}
	response := post("fixture-a", valid)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"saved"`) ||
		len(s.calls) != 1 || s.calls[0] != "instance-a" {
		t.Fatal("the instance must come from the token")
	}
	s.failWith = errors.New("private upstream contact data")
	response = post("fixture-b", valid)
	if response.Code != http.StatusBadGateway || response.Body.String() != `{"error":"contact_save_unconfirmed"}` ||
		len(s.calls) != 2 || s.calls[1] != "instance-b" {
		t.Fatal("unexpected error response or instance")
	}
}
