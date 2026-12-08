package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/m0tay/mach/internal/control"
	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// renderHuman prints the human form of the read commands that have one. It
// reports whether it handled the response; unhandled responses fall through to
// printResponse.
func renderHuman(ctx context.Context, out, errOut io.Writer, conn *grpc.ClientConn, root, command string, system bool, response proto.Message) (bool, error) {
	switch message := response.(type) {
	case *api.StatusResponse:
		return true, renderSystemStatus(ctx, out, conn, root, message)
	case *api.DoctorResponse:
		return true, renderDoctor(ctx, out, conn, root, message)
	case *api.GetEngineResponse:
		switch command {
		case "docker status":
			return true, renderDockerStatus(ctx, out, conn, root, message.GetEngine())
		case "k8s status":
			return true, renderK3sStatus(ctx, out, conn, root, message.GetEngine())
		default:
			return true, renderContainerStatus(out, message.GetEngine())
		}
	case *api.ListMachinesResponse:
		if strings.HasPrefix(command, "network status") {
			return true, renderNetworkStatus(ctx, out, errOut, conn, root, strings.TrimSpace(strings.TrimPrefix(command, "network status")))
		}
		return true, printMachinesHint(ctx, out, errOut, conn, message.GetMachines(), system)
	case *api.ListNetworksResponse:
		return true, renderNetworkList(out, message)
	case *api.GetNetworkResponse:
		return true, renderNetworkInspect(out, message)
	case *api.GetMachineResponse:
		if command == "vm default" {
			_, err := fmt.Fprintln(out, message.GetMachine().GetName())
			return true, err
		}
		return true, printMachine(out, root, message.GetMachine())
	case *api.SetDefaultMachineResponse:
		_, err := fmt.Fprintf(out, "default: %s\n", message.GetMachine().GetName())
		return true, err
	case *api.GetConfigResponse:
		if command != "config list" {
			return false, nil
		}
		rows := make([][]string, 0, len(message.GetEntries()))
		for _, entry := range message.GetEntries() {
			rows = append(rows, []string{entry.GetKey(), entry.GetValue()})
		}
		return true, table(out, []string{"KEY", "VALUE"}, rows)
	case *api.SetConfigResponse:
		_, err := fmt.Fprintf(out, "%s: %s\n", message.GetEntry().GetKey(), message.GetEntry().GetValue())
		return true, err
	case *api.MigrateResponse:
		if !message.GetChanged() {
			_, err := fmt.Fprintf(out, "schema: %d (unchanged)\n", message.GetSchemaVersion())
			return true, err
		}
		return true, block(out,
			field{"schema", fmt.Sprint(message.GetSchemaVersion())},
			field{"backup", message.GetBackupPath()})
	}
	return false, nil
}

// adminErrorMessage turns a controller error into one line that says what
// failed and, where one exists, what to run next.
func adminErrorMessage(command, root string, err error) string {
	message := status.Convert(err).Message()
	next := ""
	switch code := status.Code(err); {
	case code == codes.Unavailable && (strings.Contains(message, "dial unix") || strings.Contains(message, "connection error")):
		return fmt.Sprintf("machctl %s: controller not reachable at %s; run 'machctl system start'", command, control.SocketPath(root))
	case code == codes.NotFound && strings.HasPrefix(message, "machine "):
		next = "machctl vm ls"
	case code == codes.NotFound && strings.HasPrefix(message, "configuration key"):
		next = "machctl config list"
	case code == codes.NotFound && message == NoDefaultMachineHint:
		next = "machctl vm create debian"
	case code == codes.NotFound && strings.Contains(message, "not configured") && strings.HasPrefix(command, "docker"):
		next = "machctl docker import ABSOLUTE_STOPPED_MACHINE_DIRECTORY"
	}
	line := "machctl " + command + ": " + message
	if next != "" {
		line += "; run '" + next + "'"
	}
	if (status.Code(err) == codes.DeadlineExceeded || status.Code(err) == codes.Unavailable) && invocationRequestID != "" {
		line += "; see: machctl system logs --file controller --request " + invocationRequestID
	}
	return line
}

func printResponseWithoutLegacyVmnet(out io.Writer, response proto.Message) error {
	data, err := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}).Marshal(response)
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	removeLegacyVmnet(value)
	return json.NewEncoder(out).Encode(value)
}

func removeLegacyVmnet(value any) {
	switch value := value.(type) {
	case map[string]any:
		delete(value, "vmnet")
		for _, child := range value {
			removeLegacyVmnet(child)
		}
	case []any:
		for _, child := range value {
			removeLegacyVmnet(child)
		}
	}
}

func printNetworkStatusJSON(ctx context.Context, out io.Writer, conn *grpc.ClientConn, machines *api.ListMachinesResponse) error {
	helperResponse, err := api.NewMachineServiceClient(conn).ListNetworks(ctx, &api.ListNetworksRequest{})
	helper := helperResponse.GetHelper()
	if err != nil {
		helper = &api.HelperStatus{Available: false, Socket: defaultNetworkHelperSocket(), Message: status.Convert(err).Message()}
	} else if helper == nil {
		helper = &api.HelperStatus{Available: false, Socket: defaultNetworkHelperSocket()}
	}
	data, err := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}).Marshal(machines)
	if err != nil {
		return err
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	removeLegacyVmnet(value)
	helperData, err := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}).Marshal(helper)
	if err != nil {
		return err
	}
	var helperValue any
	if err := json.Unmarshal(helperData, &helperValue); err != nil {
		return err
	}
	value["helper"] = helperValue
	return json.NewEncoder(out).Encode(value)
}

func defaultNetworkHelperSocket() string {
	return "/var/run/mach-network/" + strconv.Itoa(os.Getuid()) + "/control.sock"
}

// NoDefaultMachineHint is the controller's no-default message.
const NoDefaultMachineHint = control.NoDefaultMachineMessage
