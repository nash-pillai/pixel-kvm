package camera

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/ivfreader"
)

// VideoSource feeds encoded video samples into a Pion WebRTC track and serves JPEG snapshots.
type VideoSource interface {
	Start(ctx context.Context, track *webrtc.TrackLocalStaticSample) error
	SnapshotJPEG() ([]byte, error)
}

const (
	mockCanvasW = 1280
	mockCanvasH = 720
)

// MockSource generates a live synthetic UEFI/BIOS diagnostic video feed displaying
// current resolution, target FPS, digital zoom, AF/AE lock state, and UTC clock.
type MockSource struct {
	ctrl       *Controller
	frameCount atomic.Uint64

	mu        sync.RWMutex
	lastFrame *image.RGBA
}

// NewMockSource creates a synthetic BIOS/UEFI camera source.
func NewMockSource(ctrl *Controller) *MockSource {
	return &MockSource{ctrl: ctrl}
}

// SnapshotJPEG renders the current BIOS diagnostic frame as a JPEG image.
func (m *MockSource) SnapshotJPEG() ([]byte, error) {
	m.mu.RLock()
	img := m.lastFrame
	m.mu.RUnlock()

	if img == nil {
		img = RenderBIOSFrame(m.ctrl.Get(), m.frameCount.Add(1), time.Now().UTC())
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Start runs the mock frame generator and encodes VP8 IVF samples via ffmpeg into track.
// If ffmpeg is not installed, it continues updating snapshots in memory without failing.
func (m *MockSource) Start(ctx context.Context, track *webrtc.TrackLocalStaticSample) error {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		log.Printf("[camera:mock] ffmpeg not found in PATH (%v); running snapshot-only mock loop", err)
		return m.runSnapshotOnlyLoop(ctx)
	}

	subCh, cancelSub := m.ctrl.Subscribe()
	defer cancelSub()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := func() error {
			ctrl := m.ctrl.Get()
			runCtx, runCancel := context.WithCancel(ctx)
			defer runCancel()

			errCh := make(chan error, 1)
			go func(fps int) {
				errCh <- m.streamFFmpegSession(runCtx, ffmpegPath, fps, track)
			}(ctrl.FPS)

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
					log.Printf("[camera:mock] encoder loop exited (%v); restarting in 500ms", err)
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(500 * time.Millisecond):
					}
					return nil
				case updated := <-subCh:
					// Only restart the encoder pipe when FPS changes; resolution/zoom/lock HUD
					// updates live on the next rendered frame without dropping the stream.
					if updated.FPS != ctrl.FPS {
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

func (m *MockSource) runSnapshotOnlyLoop(ctx context.Context) error {
	for {
		ctrl := m.ctrl.Get()
		img := RenderBIOSFrame(ctrl, m.frameCount.Add(1), time.Now().UTC())
		m.mu.Lock()
		m.lastFrame = img
		m.mu.Unlock()

		interval := time.Second / time.Duration(max(ctrl.FPS, 1))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func (m *MockSource) streamFFmpegSession(ctx context.Context, ffmpegPath string, fps int, track *webrtc.TrackLocalStaticSample) error {
	if fps <= 0 {
		fps = DefaultFPS
	}
	cmd := exec.CommandContext(
		ctx,
		ffmpegPath,
		"-hide_banner",
		"-loglevel", "error",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", mockCanvasW, mockCanvasH),
		"-r", strconv.Itoa(fps),
		"-i", "pipe:0",
		"-c:v", "libvpx",
		"-deadline", "realtime",
		"-cpu-used", "8",
		"-b:v", "2500k",
		"-maxrate", "3000k",
		"-bufsize", "1500k",
		"-keyint_min", strconv.Itoa(fps),
		"-g", strconv.Itoa(fps*2),
		"-auto-alt-ref", "0",
		"-lag-in-frames", "0",
		"-f", "ivf",
		"pipe:1",
	)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("ffmpeg stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("ffmpeg stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start ffmpeg: %w", err)
	}

	// Writer goroutine: renders BIOS frames at target FPS and feeds raw RGBA into ffmpeg.
	writeErrCh := make(chan error, 1)
	go func() {
		defer stdin.Close()
		ticker := time.NewTicker(time.Second / time.Duration(fps))
		defer ticker.Stop()

		for {
			img := RenderBIOSFrame(m.ctrl.Get(), m.frameCount.Add(1), time.Now().UTC())
			m.mu.Lock()
			m.lastFrame = img
			m.mu.Unlock()

			if _, err := stdin.Write(img.Pix); err != nil {
				writeErrCh <- err
				return
			}
			select {
			case <-ctx.Done():
				writeErrCh <- ctx.Err()
				return
			case <-ticker.C:
			}
		}
	}()

	// Reader: parses VP8 IVF frames from ffmpeg stdout and pushes them into the WebRTC track.
	ivf, header, err := ivfreader.NewWith(stdout)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("ivf header: %w", err)
	}
	frameDuration := time.Second / time.Duration(fps)
	if header != nil && header.TimebaseNumerator > 0 && header.TimebaseDenominator > 0 {
		d := time.Duration(float64(time.Second) * float64(header.TimebaseNumerator) / float64(header.TimebaseDenominator))
		if d > 0 && d < 2*time.Second {
			frameDuration = d
		}
	}

	for {
		frame, _, err := ivf.ParseNextFrame()
		if err != nil {
			if err == io.EOF || ctx.Err() != nil {
				break
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return fmt.Errorf("ivf read: %w", err)
		}
		if track != nil && len(frame) > 0 {
			if writeErr := track.WriteSample(media.Sample{
				Data:     frame,
				Duration: frameDuration,
			}); writeErr != nil {
				log.Printf("[camera:mock] track.WriteSample error: %v", writeErr)
			}
		}
	}

	_ = cmd.Wait()
	select {
	case <-writeErrCh:
	default:
	}
	return ctx.Err()
}

// RenderBIOSFrame generates a crisp 1280x720 UEFI/BIOS diagnostic test pattern showing
// live resolution, target FPS, degradation preference, digital zoom, AF/AE lock, and UTC clock.
func RenderBIOSFrame(ctrl Controls, frameNum uint64, now time.Time) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, mockCanvasW, mockCanvasH))

	bg := color.RGBA{12, 22, 46, 255}          // Classic UEFI deep navy
	headerBg := color.RGBA{26, 78, 152, 255}   // UEFI header blue
	panelBg := color.RGBA{18, 32, 64, 255}     // Card background
	border := color.RGBA{96, 165, 250, 255}    // Light blue accent
	white := color.RGBA{240, 246, 255, 255}    // Crisp text
	yellow := color.RGBA{250, 204, 21, 255}    // Highlight
	green := color.RGBA{74, 222, 128, 255}     // Active/OK
	cyan := color.RGBA{34, 211, 238, 255}      // Telemetry
	muted := color.RGBA{148, 163, 184, 255}    // Secondary text

	fillRect(img, 0, 0, mockCanvasW, mockCanvasH, bg)
	fillRect(img, 0, 0, mockCanvasW, 56, headerBg)
	drawRectOutline(img, 20, 76, mockCanvasW-40, mockCanvasH-120, border, 2)

	// Header
	drawText(img, 28, 18, "PIXEL-KVM UEFI / BIOS DIAGNOSTIC DISPLAY  [MOCK CAMERA]", 3, white)

	// Left panel: Live Camera & Stream Telemetry
	fillRect(img, 40, 96, 600, 320, panelBg)
	drawRectOutline(img, 40, 96, 600, 320, border, 1)
	drawText(img, 58, 114, "VIDEO PIPELINE (RESOLUTION-FIRST)", 2, yellow)

	resLabel := fmt.Sprintf("%s (%dx%d)", strings.ToUpper(ctrl.Resolution), ctrl.Width, ctrl.Height)
	drawText(img, 58, 156, fmt.Sprintf("RESOLUTION : %s", resLabel), 2, green)
	drawText(img, 58, 190, fmt.Sprintf("TARGET FPS : %d FPS", ctrl.FPS), 2, cyan)
	drawText(img, 58, 224, fmt.Sprintf("DEGRADATION: %s", ctrl.DegradationPreference), 2, white)
	drawText(img, 58, 258, fmt.Sprintf("ZOOM       : %.1fX", ctrl.Zoom), 2, yellow)
	drawText(img, 58, 292, fmt.Sprintf("FOCUS LOCK : %s", onOff(ctrl.FocusLock)), 2, lockColor(ctrl.FocusLock, green, muted))
	drawText(img, 58, 326, fmt.Sprintf("EXPOS LOCK : %s", onOff(ctrl.ExposureLock)), 2, lockColor(ctrl.ExposureLock, green, muted))
	drawText(img, 58, 360, fmt.Sprintf("UTC CLOCK  : %s", now.UTC().Format("2006-01-02 15:04:05.0")), 2, white)
	drawText(img, 58, 388, fmt.Sprintf("FRAME SEQ  : #%06d", frameNum), 2, muted)

	// Right panel: Simulated BIOS Menu & Zoom Crop Visualizer
	fillRect(img, 660, 96, 580, 320, panelBg)
	drawRectOutline(img, 660, 96, 580, 320, border, 1)
	drawText(img, 678, 114, "BIOS SETUP UTILITY v2.4 (USB BOOT HID)", 2, yellow)
	drawText(img, 678, 154, "> SYSTEM SUMMARY", 2, white)
	drawText(img, 678, 184, "  BOOT ORDER      : NVME0 / USB-HID READY", 2, muted)
	drawText(img, 678, 214, "  NETWORKING      : TAILSCALE-ONLY CONTROL", 2, green)
	drawText(img, 678, 244, "  HOTKEYS         : DEL / F2 / F10 / F12", 2, cyan)

	// Zoom indicator box (shrinks as zoom increases to visualize SCALER_CROP_REGION)
	boxX, boxY, boxW, boxH := 680, 286, 540, 110
	drawRectOutline(img, boxX, boxY, boxW, boxH, muted, 1)
	z := ctrl.Zoom
	if z < 1.0 {
		z = 1.0
	}
	cropW := int(float64(boxW) / z)
	cropH := int(float64(boxH) / z)
	cropX := boxX + (boxW-cropW)/2
	cropY := boxY + (boxH-cropH)/2
	drawRectOutline(img, cropX, cropY, cropW, cropH, yellow, 2)
	drawText(img, boxX+10, boxY+8, fmt.Sprintf("CROP REGION %.1fX", z), 2, yellow)

	// Bottom panel: Text Sharpness & Symbol Legibility Chart
	fillRect(img, 40, 438, 1200, 210, panelBg)
	drawRectOutline(img, 40, 438, 1200, 210, border, 1)
	drawText(img, 58, 456, "TEXT LEGIBILITY & 1PASSWORD SYMBOL CHART", 2, yellow)
	drawText(img, 58, 492, "UPPER: ABCDEFGHIJKLMNOPQRSTUVWXYZ  0123456789", 2, white)
	drawText(img, 58, 524, "CONFUSABLES: 0O 1lI 2Z 5S 8B [] {} () <>", 2, cyan)
	drawText(img, 58, 556, "SYMBOLS: !@#$%^&*()_+-=[]{}|;:'\",.<>?/`~", 2, green)

	// Moving live heartbeat bar so video motion is visibly unmistakable
	barX := 58 + int((frameNum*16)%1100)
	fillRect(img, barX, 600, 64, 18, green)
	drawRectOutline(img, 58, 598, 1164, 22, muted, 1)

	// Footer
	drawText(img, 24, mockCanvasH-32, "F2:SETUP  DEL:UEFI  F10:SAVE  F12:BOOT  CTRL+ALT+DEL:REBOOT  ESC:EXIT", 2, muted)
	return img
}

func onOff(v bool) string {
	if v {
		return "LOCKED (ON)"
	}
	return "AUTO (OFF)"
}

func lockColor(v bool, on, off color.RGBA) color.RGBA {
	if v {
		return on
	}
	return off
}

func fillRect(img *image.RGBA, x, y, w, h int, c color.RGBA) {
	b := img.Bounds()
	x0, y0 := max(x, b.Min.X), max(y, b.Min.Y)
	x1, y1 := min(x+w, b.Max.X), min(y+h, b.Max.Y)
	for py := y0; py < y1; py++ {
		off := img.PixOffset(x0, py)
		for px := x0; px < x1; px++ {
			img.Pix[off] = c.R
			img.Pix[off+1] = c.G
			img.Pix[off+2] = c.B
			img.Pix[off+3] = c.A
			off += 4
		}
	}
}

func drawRectOutline(img *image.RGBA, x, y, w, h int, c color.RGBA, thick int) {
	fillRect(img, x, y, w, thick, c)
	fillRect(img, x, y+h-thick, w, thick, c)
	fillRect(img, x, y, thick, h, c)
	fillRect(img, x+w-thick, y, thick, h, c)
}

func drawText(img *image.RGBA, x, y int, s string, scale int, c color.RGBA) {
	if scale < 1 {
		scale = 1
	}
	cx := x
	for _, r := range strings.ToUpper(s) {
		glyph, ok := font5x7[r]
		if !ok {
			glyph = font5x7[' ']
		}
		for row := 0; row < 7; row++ {
			bits := glyph[row]
			for col := 0; col < 5; col++ {
				if bits&(1<<(4-col)) != 0 {
					fillRect(img, cx+col*scale, y+row*scale, scale, scale, c)
				}
			}
		}
		cx += 6 * scale
	}
}

// Compact 5x7 uppercase ASCII bitmap font (zero external font file dependencies).
var font5x7 = map[rune][7]byte{
	' ': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	'!': {0x04, 0x04, 0x04, 0x04, 0x04, 0x00, 0x04},
	'"': {0x0A, 0x0A, 0x00, 0x00, 0x00, 0x00, 0x00},
	'#': {0x0A, 0x1F, 0x0A, 0x0A, 0x1F, 0x0A, 0x00},
	'$': {0x04, 0x0F, 0x14, 0x0E, 0x05, 0x1E, 0x04},
	'%': {0x19, 0x1A, 0x04, 0x04, 0x0B, 0x13, 0x00},
	'&': {0x0C, 0x12, 0x14, 0x08, 0x15, 0x12, 0x0D},
	'\'': {0x04, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00},
	'(': {0x02, 0x04, 0x08, 0x08, 0x08, 0x04, 0x02},
	')': {0x08, 0x04, 0x02, 0x02, 0x02, 0x04, 0x08},
	'*': {0x00, 0x0A, 0x04, 0x1F, 0x04, 0x0A, 0x00},
	'+': {0x00, 0x04, 0x04, 0x1F, 0x04, 0x04, 0x00},
	',': {0x00, 0x00, 0x00, 0x00, 0x00, 0x04, 0x08},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
	'.': {0x00, 0x00, 0x00, 0x00, 0x00, 0x0C, 0x0C},
	'/': {0x01, 0x02, 0x04, 0x04, 0x08, 0x10, 0x00},
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x08, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x02, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	':': {0x00, 0x0C, 0x0C, 0x00, 0x0C, 0x0C, 0x00},
	';': {0x00, 0x04, 0x04, 0x00, 0x04, 0x04, 0x08},
	'<': {0x02, 0x04, 0x08, 0x10, 0x08, 0x04, 0x02},
	'=': {0x00, 0x00, 0x1F, 0x00, 0x1F, 0x00, 0x00},
	'>': {0x08, 0x04, 0x02, 0x01, 0x02, 0x04, 0x08},
	'?': {0x0E, 0x11, 0x01, 0x02, 0x04, 0x00, 0x04},
	'@': {0x0E, 0x11, 0x17, 0x15, 0x17, 0x10, 0x0E},
	'A': {0x0E, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'B': {0x1E, 0x11, 0x11, 0x1E, 0x11, 0x11, 0x1E},
	'C': {0x0E, 0x11, 0x10, 0x10, 0x10, 0x11, 0x0E},
	'D': {0x1E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x1E},
	'E': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x1F},
	'F': {0x1F, 0x10, 0x10, 0x1E, 0x10, 0x10, 0x10},
	'G': {0x0E, 0x11, 0x10, 0x17, 0x11, 0x11, 0x0F},
	'H': {0x11, 0x11, 0x11, 0x1F, 0x11, 0x11, 0x11},
	'I': {0x0E, 0x04, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'J': {0x07, 0x02, 0x02, 0x02, 0x02, 0x12, 0x0C},
	'K': {0x11, 0x12, 0x14, 0x18, 0x14, 0x12, 0x11},
	'L': {0x10, 0x10, 0x10, 0x10, 0x10, 0x10, 0x1F},
	'M': {0x11, 0x1B, 0x15, 0x15, 0x11, 0x11, 0x11},
	'N': {0x11, 0x19, 0x15, 0x13, 0x11, 0x11, 0x11},
	'O': {0x0E, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'P': {0x1E, 0x11, 0x11, 0x1E, 0x10, 0x10, 0x10},
	'Q': {0x0E, 0x11, 0x11, 0x11, 0x15, 0x12, 0x0D},
	'R': {0x1E, 0x11, 0x11, 0x1E, 0x14, 0x12, 0x11},
	'S': {0x0F, 0x10, 0x10, 0x0E, 0x01, 0x01, 0x1E},
	'T': {0x1F, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'U': {0x11, 0x11, 0x11, 0x11, 0x11, 0x11, 0x0E},
	'V': {0x11, 0x11, 0x11, 0x11, 0x11, 0x0A, 0x04},
	'W': {0x11, 0x11, 0x11, 0x15, 0x15, 0x1B, 0x11},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	'Z': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x10, 0x1F},
	'[': {0x0E, 0x08, 0x08, 0x08, 0x08, 0x08, 0x0E},
	'\\': {0x10, 0x08, 0x04, 0x04, 0x02, 0x01, 0x00},
	']': {0x0E, 0x02, 0x02, 0x02, 0x02, 0x02, 0x0E},
	'^': {0x04, 0x0A, 0x11, 0x00, 0x00, 0x00, 0x00},
	'_': {0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x1F},
	'`': {0x08, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00},
	'{': {0x02, 0x04, 0x04, 0x08, 0x04, 0x04, 0x02},
	'|': {0x04, 0x04, 0x04, 0x04, 0x04, 0x04, 0x04},
	'}': {0x08, 0x04, 0x04, 0x02, 0x04, 0x04, 0x08},
	'~': {0x00, 0x00, 0x08, 0x15, 0x02, 0x00, 0x00},
}
