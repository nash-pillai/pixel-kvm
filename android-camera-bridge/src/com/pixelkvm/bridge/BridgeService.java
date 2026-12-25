package com.pixelkvm.bridge;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.Service;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.graphics.ImageFormat;
import android.graphics.Rect;
import android.graphics.YuvImage;
import android.hardware.camera2.CameraCaptureSession;
import android.hardware.camera2.CameraCharacteristics;
import android.hardware.camera2.CameraDevice;
import android.hardware.camera2.CameraManager;
import android.hardware.camera2.CaptureRequest;
import android.hardware.camera2.CaptureResult;
import android.hardware.camera2.TotalCaptureResult;
import android.hardware.camera2.params.StreamConfigurationMap;
import android.media.Image;
import android.media.ImageReader;
import android.net.Uri;
import android.os.Build;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.IBinder;
import android.os.PowerManager;
import android.util.Log;
import android.util.Range;
import android.util.Size;
import android.util.SizeF;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Serves the rear camera as MJPEG on 127.0.0.1:18080 for the pixel-kvm daemon.
 *
 * The camera only runs while at least one client is streaming, and closes a few
 * seconds after the last one leaves. Every request must carry ?key= matching the
 * key the daemon passed in the start intent.
 *
 * Endpoints: GET /frame?after=N (long-polls for the newest frame newer than N;
 * X-Frame-Seq carries its number, 204 if none arrives within 5s), GET /stream
 * (multipart MJPEG), GET /snapshot.jpg, GET|POST /controls (POST takes size=WxH,
 * fps, zoom, quality, focusLock=0|1, exposureLock=0|1).
 *
 * The camera only encodes JPEG at 1080p and up, so smaller sizes are captured
 * as YUV and compressed here.
 */
public class BridgeService extends Service {
    private static final String TAG = "PixelKVMBridge";
    private static final int PORT = 18080;
    private static final long CLOSE_DELAY_MS = 10_000;

    private volatile String key;

    private HandlerThread camThread;
    private Handler cam;
    private CameraManager manager;
    private Lens wide; // the main back camera
    // Set only on phones without CONTROL_ZOOM_RATIO (Android 10 and older) that expose
    // the ultrawide as its own camera; zooming below 1x then switches to it.
    private Lens ultrawide;
    private Lens open; // the lens "device" belongs to; camera thread only
    private CameraDevice device;
    private CameraCaptureSession session;
    private ImageReader reader;
    private PowerManager.WakeLock wakeLock;
    private volatile Float focusDistance; // last AF result, used for focus lock

    // Controls; guarded by "this".
    private int width = 1920, height = 1080, fps = 10, quality = 75;
    private float zoom = 1f;
    private boolean focusLock, exposureLock;

    // Latest frame; guarded by frameLock.
    private final Object frameLock = new Object();
    private byte[] frame;
    private long frameSeq;
    private long frameTime; // wall-clock ms when the frame arrived from the camera

    private int clients; // guarded by "this"
    private final Runnable closeIfIdle = () -> {
        synchronized (this) {
            if (clients == 0) closeCamera();
        }
    };

    private ServerSocket server;
    private final ExecutorService pool = Executors.newCachedThreadPool();

    @Override
    public void onCreate() {
        super.onCreate();
        NotificationManager nm = getSystemService(NotificationManager.class);
        nm.createNotificationChannel(new NotificationChannel("kvm", "Pixel KVM camera", NotificationManager.IMPORTANCE_LOW));
        Notification n = new Notification.Builder(this, "kvm")
                .setContentTitle("Pixel KVM")
                .setContentText("Camera bridge ready")
                .setSmallIcon(android.R.drawable.ic_menu_camera)
                .setOngoing(true)
                .build();
        if (Build.VERSION.SDK_INT >= 29) startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_CAMERA);
        else startForeground(1, n);

        wakeLock = getSystemService(PowerManager.class).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "pixelkvm:camera");
        camThread = new HandlerThread("camera");
        camThread.start();
        cam = new Handler(camThread.getLooper());
        manager = getSystemService(CameraManager.class);
        pickCamera();
        pool.execute(this::serve);
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String k = intent == null ? null : intent.getStringExtra("key");
        if (k != null && !k.isEmpty()) key = k;
        return START_NOT_STICKY; // the daemon restarts us with a fresh key
    }

    @Override
    public void onDestroy() {
        try {
            if (server != null) server.close();
        } catch (IOException ignored) {
        }
        pool.shutdownNow();
        cam.post(this::closeCamera);
        camThread.quitSafely();
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    // ---------------------------------------------------------------- camera

    private static class Lens {
        final String id;
        final CameraCharacteristics chars;
        final List<Size> sizes = new ArrayList<>();
        final Set<Size> jpegSizes = new HashSet<>(); // sizes the camera encodes itself
        float base = 1f; // zoom value at which this lens is uncropped (crop-zoom phones only)

        Lens(String id, CameraCharacteristics chars) {
            this.id = id;
            this.chars = chars;
            StreamConfigurationMap map = chars.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP);
            int minJpeg = Integer.MAX_VALUE;
            for (Size s : map.getOutputSizes(ImageFormat.JPEG)) {
                if (!usable(s)) continue;
                sizes.add(s);
                jpegSizes.add(s);
                minJpeg = Math.min(minJpeg, s.getWidth() * s.getHeight());
            }
            for (Size s : map.getOutputSizes(ImageFormat.YUV_420_888)) {
                if (usable(s) && s.getWidth() * s.getHeight() < minJpeg) sizes.add(s);
            }
            sizes.sort((a, b) -> b.getWidth() * b.getHeight() - a.getWidth() * a.getHeight());
        }

        /** Focal length relative to the sensor width: smaller means a wider view. */
        float relativeFocal() {
            float[] f = chars.get(CameraCharacteristics.LENS_INFO_AVAILABLE_FOCAL_LENGTHS);
            SizeF sensor = chars.get(CameraCharacteristics.SENSOR_INFO_PHYSICAL_SIZE);
            return f == null || f.length == 0 || sensor == null ? 0 : f[0] / sensor.getWidth();
        }

        /** The camera's own zoom control, or null if zoom has to be done by cropping. */
        Range<Float> zoomRatio() {
            return Build.VERSION.SDK_INT >= 30 ? chars.get(CameraCharacteristics.CONTROL_ZOOM_RATIO_RANGE) : null;
        }
    }

    private void pickCamera() {
        try {
            for (String id : manager.getCameraIdList()) {
                CameraCharacteristics c = manager.getCameraCharacteristics(id);
                Integer facing = c.get(CameraCharacteristics.LENS_FACING);
                if (facing == null || facing != CameraCharacteristics.LENS_FACING_BACK) continue;
                if (wide == null) {
                    wide = new Lens(id, c);
                    if (wide.zoomRatio() != null) return; // zooms across lenses by itself
                    continue;
                }
                Lens l = new Lens(id, c);
                float ratio = l.relativeFocal() / wide.relativeFocal();
                if (ratio > 0 && ratio < 0.9f && (ultrawide == null || ratio < ultrawide.base)) {
                    l.base = ratio;
                    ultrawide = l;
                }
            }
        } catch (Exception e) {
            Log.e(TAG, "pickCamera", e);
        }
    }

    /** The lens for the current zoom, or null if the phone has no back camera. */
    private synchronized Lens lens() {
        return ultrawide != null && zoom < 1f ? ultrawide : wide;
    }

    /** Supported zoom values across all lenses. */
    private Range<Float> zoomRange() {
        if (wide == null) return new Range<>(1f, 1f);
        Range<Float> r = wide.zoomRatio();
        if (r != null) return r;
        Float max = wide.chars.get(CameraCharacteristics.SCALER_AVAILABLE_MAX_DIGITAL_ZOOM);
        return new Range<>(ultrawide != null ? ultrawide.base : 1f, max == null ? 1f : Math.max(1f, max));
    }

    /** Centered sensor crop that magnifies by factor. */
    private static Rect crop(CameraCharacteristics c, float factor) {
        Rect a = c.get(CameraCharacteristics.SENSOR_INFO_ACTIVE_ARRAY_SIZE);
        int w = (int) (a.width() / factor), h = (int) (a.height() / factor);
        int x = (a.width() - w) / 2, y = (a.height() - h) / 2;
        return new Rect(x, y, x + w, y + h);
    }

    private static boolean usable(Size s) {
        float ar = (float) s.getWidth() / s.getHeight();
        boolean common = Math.abs(ar - 16f / 9) < 0.02 || Math.abs(ar - 4f / 3) < 0.02;
        return common && s.getWidth() >= 640;
    }

    private synchronized void acquire() {
        clients++;
        cam.removeCallbacks(closeIfIdle);
        if (clients == 1) cam.post(this::openCamera);
    }

    private synchronized void release() {
        clients--;
        if (clients == 0) cam.postDelayed(closeIfIdle, CLOSE_DELAY_MS);
    }

    private void openCamera() {
        Lens l = lens();
        if (device != null || l == null) return;
        try {
            if (!wakeLock.isHeld()) wakeLock.acquire();
            open = l;
            focusDistance = null; // focus distances don't carry over between lenses
            manager.openCamera(l.id, new CameraDevice.StateCallback() {
                @Override
                public void onOpened(CameraDevice d) {
                    device = d;
                    startSession();
                }

                @Override
                public void onDisconnected(CameraDevice d) {
                    Log.w(TAG, "camera disconnected");
                    d.close();
                    if (device == null || device == d) closeCamera();
                }

                @Override
                public void onError(CameraDevice d, int error) {
                    Log.e(TAG, "camera error " + error);
                    d.close();
                    if (device == null || device == d) closeCamera();
                }
            }, cam);
        } catch (Exception e) {
            Log.e(TAG, "openCamera", e);
            closeCamera();
        }
    }

    private void closeCamera() {
        if (session != null) session.close();
        if (device != null) device.close();
        if (reader != null) reader.close();
        session = null;
        device = null;
        reader = null;
        if (wakeLock.isHeld()) wakeLock.release();
    }

    /** (Re)creates the capture session at the current size. Runs on the camera thread. */
    @SuppressWarnings("deprecation")
    private void startSession() {
        if (device == null) return;
        if (lens() != open) { // the zoom changed while the camera was opening
            closeCamera();
            openCamera();
            return;
        }
        if (session != null) session.close();
        if (reader != null) reader.close();
        Size size = chooseSize();
        boolean yuv = !open.jpegSizes.contains(size);
        reader = ImageReader.newInstance(size.getWidth(), size.getHeight(),
                yuv ? ImageFormat.YUV_420_888 : ImageFormat.JPEG, 3);
        reader.setOnImageAvailableListener(r -> {
            Image img = r.acquireLatestImage();
            if (img == null) return;
            try {
                byte[] b;
                if (yuv) {
                    int q;
                    synchronized (this) {
                        q = quality;
                    }
                    b = yuvToJpeg(img, q);
                } else {
                    ByteBuffer buf = img.getPlanes()[0].getBuffer();
                    b = new byte[buf.remaining()];
                    buf.get(b);
                }
                synchronized (frameLock) {
                    frame = b;
                    frameTime = System.currentTimeMillis();
                    frameSeq++;
                    frameLock.notifyAll();
                }
            } finally {
                img.close();
            }
        }, cam);
        try {
            final ImageReader target = reader;
            device.createCaptureSession(Arrays.asList(reader.getSurface()), new CameraCaptureSession.StateCallback() {
                @Override
                public void onConfigured(CameraCaptureSession s) {
                    if (reader != target) {
                        s.close();
                        return;
                    }
                    session = s;
                    updateRequest();
                }

                @Override
                public void onConfigureFailed(CameraCaptureSession s) {
                    Log.e(TAG, "session config failed for " + size);
                }
            }, cam);
        } catch (Exception e) {
            Log.e(TAG, "createCaptureSession", e);
        }
    }

    private byte[] nv21;

    /** Compresses a YUV_420_888 image to JPEG via NV21. Runs on the camera thread. */
    private byte[] yuvToJpeg(Image img, int q) {
        int w = img.getWidth(), h = img.getHeight();
        int ySize = w * h;
        if (nv21 == null || nv21.length != ySize * 3 / 2) nv21 = new byte[ySize * 3 / 2];
        Image.Plane[] p = img.getPlanes();
        ByteBuffer y = p[0].getBuffer();
        int yStride = p[0].getRowStride();
        if (yStride == w) {
            y.get(nv21, 0, ySize);
        } else {
            for (int row = 0; row < h; row++) {
                y.position(row * yStride);
                y.get(nv21, row * w, w);
            }
        }
        ByteBuffer u = p[1].getBuffer(), v = p[2].getBuffer();
        int cStride = p[1].getRowStride(), cPix = p[1].getPixelStride();
        int o = ySize;
        for (int row = 0; row < h / 2; row++) {
            int base = row * cStride;
            for (int col = 0; col < w / 2; col++) {
                int i = base + col * cPix;
                nv21[o++] = v.get(i);
                nv21[o++] = u.get(i);
            }
        }
        ByteArrayOutputStream out = new ByteArrayOutputStream(ySize / 4);
        new YuvImage(nv21, ImageFormat.NV21, w, h, null).compressToJpeg(new Rect(0, 0, w, h), q, out);
        return out.toByteArray();
    }

    /** Applies controls to the repeating request. Runs on the camera thread. */
    private void updateRequest() {
        if (device == null) return;
        if (lens() != open) {
            startSession(); // switches lenses
            return;
        }
        if (session == null) return;
        try {
            CaptureRequest.Builder b = device.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW);
            b.addTarget(reader.getSurface());
            synchronized (this) {
                b.set(CaptureRequest.JPEG_QUALITY, (byte) quality);
                b.set(CaptureRequest.CONTROL_AE_TARGET_FPS_RANGE, chooseFpsRange(fps));
                float z = zoomRange().clamp(zoom);
                if (open.zoomRatio() != null) b.set(CaptureRequest.CONTROL_ZOOM_RATIO, z);
                else b.set(CaptureRequest.SCALER_CROP_REGION, crop(open.chars, z / open.base));
                b.set(CaptureRequest.CONTROL_AE_LOCK, exposureLock);
                if (focusLock && focusDistance != null) {
                    b.set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_OFF);
                    b.set(CaptureRequest.LENS_FOCUS_DISTANCE, focusDistance);
                } else {
                    b.set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_PICTURE);
                }
            }
            session.setRepeatingRequest(b.build(), new CameraCaptureSession.CaptureCallback() {
                @Override
                public void onCaptureCompleted(CameraCaptureSession s, CaptureRequest r, TotalCaptureResult res) {
                    Float d = res.get(CaptureResult.LENS_FOCUS_DISTANCE);
                    Integer af = res.get(CaptureResult.CONTROL_AF_MODE);
                    if (d != null && af != null && af != CaptureResult.CONTROL_AF_MODE_OFF) focusDistance = d;
                }
            }, cam);
        } catch (Exception e) {
            Log.e(TAG, "updateRequest", e);
        }
    }

    private synchronized Size chooseSize() {
        Lens l = lens();
        List<Size> sizes = l == null ? new ArrayList<>() : l.sizes;
        for (Size s : sizes) {
            if (s.getWidth() <= width && s.getHeight() <= height) return s;
        }
        return sizes.isEmpty() ? new Size(1920, 1080) : sizes.get(sizes.size() - 1);
    }

    /** Lowest-ceiling AE range that still reaches the target fps (longer exposures, less noise). */
    private Range<Integer> chooseFpsRange(int target) {
        Range<Integer>[] ranges = open.chars.get(CameraCharacteristics.CONTROL_AE_AVAILABLE_TARGET_FPS_RANGES);
        Range<Integer> best = null;
        for (Range<Integer> r : ranges) {
            if (r.getUpper() < target) continue;
            if (best == null || r.getUpper() < best.getUpper()
                    || (r.getUpper().equals(best.getUpper()) && r.getLower() < best.getLower())) best = r;
        }
        return best != null ? best : ranges[ranges.length - 1];
    }

    // ---------------------------------------------------------------- http

    private void serve() {
        try {
            server = new ServerSocket(PORT, 16, InetAddress.getByName("127.0.0.1"));
            while (!server.isClosed()) {
                Socket s = server.accept();
                pool.execute(() -> handle(s));
            }
        } catch (IOException e) {
            if (server != null && !server.isClosed()) Log.e(TAG, "server", e);
        }
    }

    private void handle(Socket s) {
        try (Socket sock = s) {
            BufferedReader in = new BufferedReader(new InputStreamReader(sock.getInputStream(), StandardCharsets.ISO_8859_1));
            String line = in.readLine();
            if (line == null) return;
            while (true) { // skip headers; requests carry everything in the query
                String h = in.readLine();
                if (h == null || h.isEmpty()) break;
            }
            String[] parts = line.split(" ");
            if (parts.length < 2) return;
            Uri uri = Uri.parse("http://x" + parts[1]);
            OutputStream out = sock.getOutputStream();
            String k = key;
            String given = uri.getQueryParameter("key");
            if (k == null || given == null || !MessageDigest.isEqual(k.getBytes(), given.getBytes())) {
                respond(out, 403, "text/plain", "bad key".getBytes());
                return;
            }
            switch (uri.getPath()) {
                case "/controls":
                    if (parts[0].equals("POST")) applyControls(uri);
                    respond(out, 200, "application/json", controlsJson().getBytes(StandardCharsets.UTF_8));
                    break;
                case "/frame":
                    frame(out, uri);
                    break;
                case "/snapshot.jpg":
                    snapshot(out);
                    break;
                case "/stream":
                    stream(out);
                    break;
                default:
                    respond(out, 404, "text/plain", "not found".getBytes());
            }
        } catch (Exception e) {
            // client went away
        }
    }

    private void applyControls(Uri q) {
        boolean newSize = false;
        synchronized (this) {
            String size = q.getQueryParameter("size");
            if (size != null && size.matches("\\d+x\\d+")) {
                String[] wh = size.split("x");
                width = Integer.parseInt(wh[0]);
                height = Integer.parseInt(wh[1]);
                newSize = true;
            }
            fps = clamp(intParam(q, "fps", fps), 1, 30);
            quality = clamp(intParam(q, "quality", quality), 30, 100);
            String z = q.getQueryParameter("zoom");
            if (z != null) zoom = Float.parseFloat(z);
            String f = q.getQueryParameter("focusLock");
            if (f != null) focusLock = f.equals("1");
            String e = q.getQueryParameter("exposureLock");
            if (e != null) exposureLock = e.equals("1");
        }
        cam.post(newSize ? this::startSession : this::updateRequest);
    }

    private synchronized String controlsJson() throws Exception {
        JSONObject o = new JSONObject();
        Range<Float> zr = zoomRange();
        Size s = chooseSize();
        o.put("width", s.getWidth());
        o.put("height", s.getHeight());
        o.put("fps", fps);
        o.put("quality", quality);
        o.put("zoom", zr.clamp(zoom));
        o.put("maxZoom", zr.getUpper());
        // Below 1x is the ultrawide lens.
        o.put("minZoom", zr.getLower());
        o.put("focusLock", focusLock);
        o.put("exposureLock", exposureLock);
        o.put("active", device != null);
        JSONArray arr = new JSONArray();
        if (lens() != null) for (Size z : lens().sizes) arr.put(z.getWidth() + "x" + z.getHeight());
        o.put("sizes", arr);
        return o.toString();
    }

    private byte[] waitFrame(long afterSeq, long timeoutMs) throws InterruptedException {
        long deadline = System.currentTimeMillis() + timeoutMs;
        synchronized (frameLock) {
            while (frameSeq <= afterSeq) {
                long left = deadline - System.currentTimeMillis();
                if (left <= 0) return null;
                frameLock.wait(left);
            }
            return frame;
        }
    }

    private long currentSeq() {
        synchronized (frameLock) {
            return frameSeq;
        }
    }

    private void snapshot(OutputStream out) throws Exception {
        boolean cold = device == null;
        acquire();
        try {
            // A freshly opened camera needs ~1s for auto exposure/focus to settle.
            long seq = currentSeq() + (cold ? 15 : 0);
            byte[] f = waitFrame(seq, cold ? 8000 : 5000);
            if (f == null) respond(out, 503, "text/plain", "no frame".getBytes());
            else respond(out, 200, "image/jpeg", f);
        } finally {
            release();
        }
    }

    /**
     * Returns the newest frame numbered above ?after=, waiting up to 5s for one.
     * The page fetches one frame at a time, so a slow link gets fewer frames
     * instead of a growing backlog of old ones.
     */
    private void frame(OutputStream out, Uri q) throws Exception {
        long after;
        try {
            after = Long.parseLong(q.getQueryParameter("after"));
        } catch (Exception e) {
            after = 0;
        }
        acquire();
        try {
            byte[] f;
            long seq, time;
            long deadline = System.currentTimeMillis() + 5000;
            synchronized (frameLock) {
                // A seq from before this service restarted would never be reached.
                after = Math.min(after, Math.max(frameSeq - 1, 0));
                while (frameSeq <= after) {
                    long left = deadline - System.currentTimeMillis();
                    if (left <= 0) break;
                    frameLock.wait(left);
                }
                f = frameSeq > after ? frame : null;
                seq = frameSeq;
                time = frameTime;
            }
            if (f == null) {
                out.write("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n".getBytes());
                out.flush();
                return;
            }
            out.write(("HTTP/1.1 200 OK\r\nContent-Type: image/jpeg\r\nContent-Length: " + f.length
                    + "\r\nX-Frame-Seq: " + seq + "\r\nX-Frame-Time: " + time + "\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n").getBytes());
            out.write(f);
            out.flush();
        } finally {
            release();
        }
    }

    private void stream(OutputStream out) throws Exception {
        acquire();
        try {
            out.write(("HTTP/1.1 200 OK\r\nContent-Type: multipart/x-mixed-replace; boundary=frame\r\n"
                    + "Cache-Control: no-store\r\nConnection: close\r\n\r\n").getBytes());
            out.flush();
            long seq = currentSeq();
            long next = 0;
            while (true) {
                long wait = next - System.currentTimeMillis();
                if (wait > 0) Thread.sleep(wait);
                byte[] f;
                long time;
                synchronized (frameLock) {
                    f = frameSeq > seq ? frame : null;
                    seq = frameSeq;
                }
                if (f == null) f = waitFrame(seq, 5000);
                if (f == null) continue; // camera (re)starting
                synchronized (frameLock) {
                    seq = frameSeq;
                    time = frameTime;
                }
                out.write(("--frame\r\nContent-Type: image/jpeg\r\nContent-Length: " + f.length
                        + "\r\nX-Frame-Time: " + time + "\r\n\r\n").getBytes());
                out.write(f);
                out.write("\r\n".getBytes());
                out.flush();
                int target;
                synchronized (this) {
                    target = fps;
                }
                next = System.currentTimeMillis() + 1000 / target;
            }
        } finally {
            release();
        }
    }

    private static void respond(OutputStream out, int code, String type, byte[] body) throws IOException {
        String status = code == 200 ? "OK" : code == 403 ? "Forbidden" : code == 404 ? "Not Found" : "Error";
        out.write(("HTTP/1.1 " + code + " " + status + "\r\nContent-Type: " + type + "\r\nContent-Length: "
                + body.length + "\r\nConnection: close\r\n\r\n").getBytes());
        out.write(body);
        out.flush();
    }

    private static int intParam(Uri q, String name, int def) {
        try {
            String v = q.getQueryParameter(name);
            return v == null ? def : Integer.parseInt(v);
        } catch (NumberFormatException e) {
            return def;
        }
    }

    private static int clamp(int v, int lo, int hi) {
        return Math.max(lo, Math.min(hi, v));
    }
}
