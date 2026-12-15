package camera

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strconv"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/ivfreader"
)

// FFmpegSource transcodes an external camera input (such as the Android Camera2
// localhost bridge MJPEG/H264 stream or a V4L2 device) into a resolution-first VP8
// IVF stream for Pion WebRTC, automatically reconfiguring when resolution, FPS,
// or digital zoom controls change.
type FFmpegSource struct {
	ctrl      *Controller
	inputURL  string
	bridgeURL string
}

// NewFFmpegSource creates an ffmpeg-backed video source.
func NewFFmpegSource(ctrl *Controller, inputURL, bridgeURL string) *FFmpegSource {
	return &FFmpegSource{
		ctrl:      ctrl,
		inputURL:  inputURL,
		bridgeURL: bridgeURL,
	}
}

// SnapshotJPEG fetches a snapshot from the Camera2 bridge if configured, or
// falls back to a diagnostic BIOS status frame.
func (f *FFmpegSource) SnapshotJPEG() ([]byte, error) {
	if f.bridgeURL != "" {
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Get(f.bridgeURL + "/snapshot.jpg")
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			}
		}
	}
	return NewMockSource(f.ctrl).SnapshotJPEG()
}

// BuildFFmpegArgs constructs resolution-first ffmpeg arguments for the active Controls.
func BuildFFmpegArgs(inputURL string, ctrl Controls) []string {
	// Resolution-first: preserve requested width/height and apply digital crop zoom
	// when zoom > 1.0 (for non-bridge V4L2 inputs), capping FPS to the target rate.
	vf := fmt.Sprintf("fps=%d,scale=%d:%d:force_original_aspect_ratio=decrease", ctrl.FPS, ctrl.Width, ctrl.Height)
	if ctrl.Zoom > 1.05 && ctrl.Backend != "bridge" {
		vf = fmt.Sprintf("crop=iw/%.2f:ih/%.2f,fps=%d,scale=%d:%d:force_original_aspect_ratio=decrease",
			ctrl.Zoom, ctrl.Zoom, ctrl.FPS, ctrl.Width, ctrl.Height)
	}
	bitrate := "4000k"
	if ctrl.Width >= 3840 {
		bitrate = "8000k"
	} else if ctrl.Width >= 2560 {
		bitrate = "6000k"
	}

	return []string{
		"-hide_banner",
		"-loglevel", "error",
		"-fflags", "nobuffer",
		"-flags", "low_delay",
		"-i", inputURL,
		"-vf", vf,
		"-c:v", "libvpx",
		"-deadline", "realtime",
		"-cpu-used", "6",
		"-b:v", bitrate,
		"-keyint_min", strconv.Itoa(max(ctrl.FPS, 5)),
		"-g", strconv.Itoa(max(ctrl.FPS*2, 10)),
		"-auto-alt-ref", "0",
		"-lag-in-frames", "0",
		"-f", "ivf",
		"pipe:1",
	}
}

// Start runs the ffmpeg capture/transcode pipeline and restarts it cleanly whenever
// camera controls change.
func (f *FFmpegSource) Start(ctx context.Context, track *webrtc.TrackLocalStaticSample) error {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return fmt.Errorf("ffmpeg backend requires ffmpeg in PATH: %w", err)
	}
	src := f.inputURL
	if src == "" && f.bridgeURL != "" {
		src = f.bridgeURL + "/stream"
	}
	if src == "" {
		return fmt.Errorf("ffmpeg backend requires --camera-input or --camera-bridge-url")
	}

	subCh, cancelSub := f.ctrl.Subscribe()
	defer cancelSub()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := func() error {
			ctrl := f.ctrl.Get()
			runCtx, runCancel := context.WithCancel(ctx)
			defer runCancel()

			errCh := make(chan error, 1)
			go func(c Controls) {
				errCh <- f.runOnce(runCtx, ffmpegPath, src, c, track)
			}(ctrl)

			for {
				select {
				case <-ctx.Done():
					runCancel()
					<-errCh
					return ctx.Err()
				case err := <-errCh:
					if ctx.Err() != nil {
						return ctx.Err()
					}
					log.Printf("[camera:ffmpeg] pipeline exited (%v); retrying in 1s", err)
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(time.Second):
					}
					return nil
				case updated := <-subCh:
					if updated.Resolution != ctrl.Resolution || updated.FPS != ctrl.FPS || updated.Zoom != ctrl.Zoom {
						runCancel()
						<-errCh
						return nil
					}
				}
			}
		}()
		if err != nil {
			return err
		}
	}
}

func (f *FFmpegSource) runOnce(ctx context.Context, ffmpegPath, src string, ctrl Controls, track *webrtc.TrackLocalStaticSample) error {
	args := BuildFFmpegArgs(src, ctrl)
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	ivf, _, err := ivfreader.NewWith(stdout)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("ivf header: %w", err)
	}

	frameDuration := time.Second / time.Duration(max(ctrl.FPS, 1))
	for {
		frame, _, err := ivf.ParseNextFrame()
		if err != nil {
			if err == io.EOF || ctx.Err() != nil {
				break
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return err
		}
		if track != nil && len(frame) > 0 {
			_ = track.WriteSample(media.Sample{
				Data:     frame,
				Duration: frameDuration,
			})
		}
	}
	_ = cmd.Wait()
	return ctx.Err()
}
