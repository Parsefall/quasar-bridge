//go:build !linux

package stationaudio

import (
	"context"
	"io"
)

func workerJSON(context.Context, any, any) error                           { return errVideo }
func convertVideo(context.Context, *video, float64) (io.ReadCloser, error) { return nil, errVideo }
