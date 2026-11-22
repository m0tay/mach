package main

import (
	"context"
	"fmt"
	"io"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/protobuf/encoding/protojson"
)

func runMachineLogs(ctx context.Context, client api.MachineServiceClient, args adminCommand, stdout, stderr io.Writer) int {
	stream, err := client.StreamMachineLogs(ctx, &api.StreamMachineLogsRequest{Name: args.name})
	if err != nil {
		return portalError(stderr, err)
	}
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			return 0
		}
		if err != nil {
			return portalError(stderr, err)
		}
		data := chunk.GetData()
		if args.json {
			data, err = protojson.Marshal(chunk)
			if err == nil {
				data = append(data, '\n')
			}
		}
		if err == nil {
			_, err = stdout.Write(data)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return exitFailure
		}
	}
}
