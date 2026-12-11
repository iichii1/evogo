package instance_service

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	instance_repository "github.com/evolution-foundation/evolution-go/pkg/instance/repository"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/evolution-foundation/evolution-go/pkg/runtimestate"
	whatsmeow_service "github.com/evolution-foundation/evolution-go/pkg/whatsmeow/service"
)

// stoppingWhatsmeow faz o papel do whatsmeowService: só StopClient é usado.
type stoppingWhatsmeow struct {
	whatsmeow_service.WhatsmeowService
	stopped []string
}

func (s *stoppingWhatsmeow) StopClient(instanceID, _ string) bool {
	s.stopped = append(s.stopped, instanceID)
	return true
}

// updateCounter faz o papel do repositório e conta as gravações.
type updateCounter struct {
	instance_repository.InstanceRepository
	updates int
}

func (r *updateCounter) Update(*instance_model.Instance) error {
	r.updates++
	return nil
}

// O disconnect para o cliente e deixa a configuração da instância como está: o
// connect seguinte, sem "subscribe", volta com os mesmos eventos (#111).
func TestDisconnectKeepsTheSubscribedEvents(t *testing.T) {
	wa := &stoppingWhatsmeow{}
	repo := &updateCounter{}
	svc := instances{
		instanceRepository: repo,
		config:             &config.Config{},
		clientPointer:      runtimestate.New[string, *whatsmeow.Client](),
		whatsmeowService:   wa,
		loggerWrapper:      logger_wrapper.NewLoggerManager(&config.Config{LogDirectory: t.TempDir()}),
	}

	got, err := svc.Disconnect(configuredInstance())
	if err != nil {
		t.Fatal(err)
	}
	if len(wa.stopped) != 1 || wa.stopped[0] != "i1" {
		t.Fatalf("clientes parados = %v, esperado [i1]", wa.stopped)
	}
	if got.Events != "MESSAGE,GROUP,CALL" || repo.updates != 0 {
		t.Fatalf("depois do disconnect: eventos %q, gravações %d; esperado os mesmos eventos e nenhuma gravação", got.Events, repo.updates)
	}
	if events := applyConnectSettings(got, &ConnectStruct{}, noWarn); strings.Join(events, ",") != "MESSAGE,GROUP,CALL" {
		t.Fatalf("connect sem subscribe depois do disconnect assinou %v", events)
	}
}

// O caso que apagava os eventos era o da conta logada, e o whatsmeow não deixa
// montar um cliente conectado e logado sem rede. Este teste confere o código:
// nenhuma atribuição a .Events dentro de Disconnect.
func TestDisconnectNeverChangesTheEvents(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "instance_service.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var disconnect *ast.FuncDecl
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Name.Name == "Disconnect" {
			disconnect = fn
		}
	}
	if disconnect == nil {
		t.Fatal("Disconnect não encontrado em instance_service.go")
	}
	ast.Inspect(disconnect.Body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return true
		}
		for _, lhs := range assign.Lhs {
			if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Events" {
				t.Errorf("%s: Disconnect muda os eventos assinados da instância", fset.Position(assign.Pos()))
			}
		}
		return true
	})
}
