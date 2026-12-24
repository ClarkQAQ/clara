package swagger

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	v1 "clara/internal/rpc/cloud/v1"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestSwaggerMatchesConnectServices(t *testing.T) {
	data, err := files.ReadFile("docs/api.swagger.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Swagger string
		Info    struct {
			Title   string
			Version string
		}
		BasePath            string
		Security            []map[string][]string
		SecurityDefinitions map[string]struct {
			Type string
			Name string
			In   string
		}
		Paths map[string]map[string]struct {
			Summary     string
			Description string
			OperationID string
			Security    *[]map[string][]string
			Deprecated  bool
			Consumes    []string
			Produces    []string
			Responses   map[string]struct {
				Schema struct {
					Type   string
					Format string
				}
			}
		}
		Definitions map[string]struct {
			Properties map[string]struct {
				Type        string
				Title       string
				Description string
			}
		}
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Swagger != "2.0" || spec.BasePath != "/api/rpc" {
		t.Fatalf("unexpected Swagger version or prefix: %q %q", spec.Swagger, spec.BasePath)
	}
	if spec.Info.Title != "Clara Connect API" || spec.Info.Version != "v1" {
		t.Errorf("unexpected API metadata: %+v", spec.Info)
	}
	session := spec.SecurityDefinitions["SessionToken"]
	if session.Type != "apiKey" || session.Name != "Authorization" || session.In != "header" {
		t.Fatalf("unexpected session scheme: %+v", session)
	}
	if len(spec.Security) != 1 || spec.Security[0]["SessionToken"] == nil {
		t.Fatalf("default security does not require a session token: %+v", spec.Security)
	}

	services := []protoreflect.ServiceDescriptor{
		v1.File_cloud_v1_cloud_proto.Services().ByName("CloudService"),
		v1.File_cloud_v1_pages_proto.Services().ByName("PagesService"),
		v1.File_cloud_v1_account_storage_proto.Services().ByName("AccountStorageService"),
		v1.File_cloud_v1_calendar_proto.Services().ByName("CalendarService"),
		v1.File_cloud_v1_sharing_proto.Services().ByName("SharingService"),
	}
	expected := 0
	for _, service := range services {
		expected += service.Methods().Len()
	}
	if len(spec.Paths) != expected {
		t.Errorf("Swagger describes %d paths for %d RPCs", len(spec.Paths), expected)
	}
	anonymous := []string{"GetAuthMethods", "Register", "Login", "RedeemLoginLink", "BeginPasskeyLogin", "FinishPasskeyLogin", "PreviewShareLink"}
	streamTypes := []string{"application/connect+json", "application/connect+proto"}
	for _, service := range services {
		methods := service.Methods()
		for i := range methods.Len() {
			method := methods.Get(i)
			name := string(method.Name())
			t.Run(name, func(t *testing.T) {
				path := "/" + string(service.FullName()) + "/" + name
				pathItem := spec.Paths[path]
				op, ok := pathItem["post"]
				if !ok || len(pathItem) != 1 {
					t.Fatalf("expected one POST operation at %s", path)
				}
				if strings.TrimSpace(strings.TrimPrefix(op.Summary, name)) == "" || op.OperationID == "" {
					t.Errorf("missing operation documentation: %q, %q", op.Summary, op.OperationID)
				}
				if slices.Contains(anonymous, name) {
					if op.Security == nil || len(*op.Security) != 0 {
						t.Error("anonymous operation must explicitly allow calls without a session")
					}
				} else if op.Security != nil {
					t.Error("authenticated operation must inherit default security")
				}
				options := method.Options().(*descriptorpb.MethodOptions)
				if op.Deprecated != options.GetDeprecated() {
					t.Error("deprecated flag differs from proto")
				}
				if method.IsStreamingServer() {
					if !strings.Contains(op.Description, string(method.Output().Name())) {
						t.Error("stream description must name its protobuf response message")
					}
					if !slices.Equal(op.Consumes, streamTypes) || !slices.Equal(op.Produces, streamTypes) {
						t.Error("stream must advertise Connect framing in both directions")
					}
					schema := op.Responses["200"].Schema
					if schema.Type != "string" || schema.Format != "binary" {
						t.Errorf("unexpected stream response schema: %+v", schema)
					}
				} else if len(op.Consumes) != 0 || len(op.Produces) != 0 {
					t.Error("unary operation must inherit the default JSON media type")
				}
			})
		}
	}

	cursor := spec.Definitions["v1GetTimelineRequest"].Properties["before"]
	if cursor.Type != "string" || cursor.Title == "" && cursor.Description == "" {
		t.Errorf("expected a documented ProtoJSON int64 cursor: %+v", cursor)
	}
}
