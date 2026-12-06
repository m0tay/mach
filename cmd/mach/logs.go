package main

import (
	"context"
	"fmt"
	"io"
	"time"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"google.golang.org/protobuf/encoding/protojson"
)

func runMachineLogs(ctx context.Context, client api.MachineServiceClient, args adminCommand, stdout, stderr io.Writer) int {
	stream, err := client.StreamMachineLogs(ctx, &api.StreamMachineLogsRequest{Name: args.name, Console: args.console, Previous: args.previous, Follow: args.follow})
	if err != nil {
		return portalError(stderr, err)
	}
	for {
		chunk, err := stream.Recv()
		if err == io.EOF || (args.follow && ctx.Err() == context.Canceled) {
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
			printError(stderr, err.Error())
			return exitFailure
		}
	}
}

func runSystemLogs(ctx context.Context, client api.SystemServiceClient, args adminCommand, stdout, stderr io.Writer) int {
	stream, err := client.WatchEvents(ctx, &api.WatchEventsRequest{Snapshot: !args.follow})
	if err != nil {
		return portalError(stderr, err)
	}
	for {
		event, err := stream.Recv()
		if err == io.EOF || (args.follow && ctx.Err() == context.Canceled) {
			return 0
		}
		if err != nil {
			return portalError(stderr, err)
		}
		if args.json {
			var data []byte
			data, err = protojson.Marshal(event)
			if err == nil {
				_, err = fmt.Fprintln(stdout, string(data))
			}
		} else {
			_, err = fmt.Fprintf(stdout, "%d\t%s\t%s\t%s\t%s\n", event.GetSequence(),
				event.GetOccurredAt().AsTime().Format(time.RFC3339Nano), event.GetKind(), event.GetResource(), event.GetMessage())
		}
		if err != nil {
			printError(stderr, err.Error())
			return exitFailure
		}
	}
}
