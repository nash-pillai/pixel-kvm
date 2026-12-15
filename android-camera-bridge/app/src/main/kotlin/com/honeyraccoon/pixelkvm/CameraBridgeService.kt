package com.honeyraccoon.pixelkvm

import android.annotation.SuppressLint
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.graphics.ImageFormat
import android.graphics.Rect
import android.hardware.camera2.CameraCaptureSession
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraDevice
import android.hardware.camera2.CameraManager
import android.hardware.camera2.CaptureRequest
import android.media.ImageReader
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import android.util.Log
import android.util.Range
import android.util.Size
import java.util.concurrent.atomic.AtomicReference

/**
 * Controls transmitted from the Go pixel-kvm daemon via POST http://127.0.0.1:18080/controls.
 */
data class BridgeControls(
    val resolution: String = "auto",
    val width: Int = 3840,
    val height: Int = 2160,
    val fps: Int = 10,
    val focusLock: Boolean = false,
    val exposureLock: Boolean = false,
    val zoom: Double = 1.0,
)

/**
 * Foreground service that captures from the Pixel rear camera (LENS_FACING_BACK) using Camera2
 * in resolution-first mode (defaulting to highest supported up to 4K 3840x2160, preferring lower
 * FPS over resolution loss so BIOS/OS text remains sharp).
 */
class CameraBridgeService : Service() {

    private val tag = "PixelKVMBridge"
    private lateinit var cameraThread: HandlerThread
    private lateinit var cameraHandler: Handler
    private lateinit var controlServer: LocalControlServer

    private var cameraDevice: CameraDevice? = null
    private var captureSession: CameraCaptureSession? = null
    private var imageReader: ImageReader? = null
    private var activeArraySize: Rect? = null
    private var selectedCameraId: String? = null

    private val currentControls = AtomicReference(BridgeControls())
    private val latestJpeg = AtomicReference<ByteArray?>(null)

    override fun onCreate() {
        super.onCreate()
        startForegroundNotification()
        cameraThread = HandlerThread("pixel-kvm-camera2").apply { start() }
        cameraHandler = Handler(cameraThread.looper)

        controlServer = LocalControlServer(
            port = 18080,
            onControlsUpdated = { updated -> applyControls(updated) },
            latestFrameProvider = { latestJpeg.get() },
            controlsProvider = { currentControls.get() },
        ).apply { start() }

        openRearCamera()
    }

    override fun onDestroy() {
        controlServer.stop()
        closeCamera()
        cameraThread.quitSafely()
        super.onDestroy()
    }

    override fun onBind(intent: Intent?): IBinder? = null

    private fun startForegroundNotification() {
        val channelId = "pixel_kvm_camera"
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.createNotificationChannel(
            NotificationChannel(channelId, "Pixel KVM Camera Bridge", NotificationManager.IMPORTANCE_LOW)
        )
        val notification = Notification.Builder(this, channelId)
            .setContentTitle("Pixel KVM Camera Bridge")
            .setContentText("Streaming rear camera to localhost:18080 (resolution-first)")
            .setSmallIcon(android.R.drawable.ic_menu_camera)
            .build()
        startForeground(1001, notification)
    }

    @SuppressLint("MissingPermission")
    private fun openRearCamera() {
        val manager = getSystemService(Context.CAMERA_SERVICE) as CameraManager
        val backId = manager.cameraIdList.firstOrNull { id ->
            val chars = manager.getCameraCharacteristics(id)
            chars.get(CameraCharacteristics.LENS_FACING) == CameraCharacteristics.LENS_FACING_BACK
        } ?: manager.cameraIdList.firstOrNull()

        if (backId == null) {
            Log.e(tag, "No camera found on device")
            return
        }
        selectedCameraId = backId
        val chars = manager.getCameraCharacteristics(backId)
        activeArraySize = chars.get(CameraCharacteristics.SENSOR_INFO_ACTIVE_ARRAY_SIZE)

        manager.openCamera(backId, object : CameraDevice.StateCallback() {
            override fun onOpened(camera: CameraDevice) {
                cameraDevice = camera
                createSessionForControls(currentControls.get())
            }

            override fun onDisconnected(camera: CameraDevice) {
                camera.close()
                cameraDevice = null
            }

            override fun onError(camera: CameraDevice, error: Int) {
                Log.e(tag, "CameraDevice error: $error")
                camera.close()
                cameraDevice = null
            }
        }, cameraHandler)
    }

    private fun selectBestSize(manager: CameraManager, cameraId: String, ctrl: BridgeControls): Size {
        val chars = manager.getCameraCharacteristics(cameraId)
        val map = chars.get(CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP)
        val jpegSizes = map?.getOutputSizes(ImageFormat.JPEG)?.toList().orEmpty()
        if (jpegSizes.isEmpty()) {
            return Size(1920, 1080)
        }

        val maxW = if (ctrl.resolution == "auto") 3840 else ctrl.width
        val maxH = if (ctrl.resolution == "auto") 2160 else ctrl.height

        // Resolution-first: choose the highest supported resolution <= target cap (up to 4K).
        val candidates = jpegSizes.filter { it.width <= maxW && it.height <= maxH }
        return (candidates.maxByOrNull { it.width * it.height }
            ?: jpegSizes.maxByOrNull { it.width * it.height }
            ?: Size(1920, 1080))
    }

    private fun createSessionForControls(ctrl: BridgeControls) {
        val device = cameraDevice ?: return
        val camId = selectedCameraId ?: return
        val manager = getSystemService(Context.CAMERA_SERVICE) as CameraManager
        val size = selectBestSize(manager, camId, ctrl)

        captureSession?.close()
        imageReader?.close()

        val reader = ImageReader.newInstance(size.width, size.height, ImageFormat.JPEG, 2)
        reader.setOnImageAvailableListener({ r ->
            val img = r.acquireLatestImage() ?: return@setOnImageAvailableListener
            try {
                val buf = img.planes[0].buffer
                val bytes = ByteArray(buf.remaining())
                buf.get(bytes)
                latestJpeg.set(bytes)
            } finally {
                img.close()
            }
        }, cameraHandler)
        imageReader = reader

        @Suppress("DEPRECATION")
        device.createCaptureSession(
            listOf(reader.surface),
            object : CameraCaptureSession.StateCallback() {
                override fun onConfigured(session: CameraCaptureSession) {
                    captureSession = session
                    updateRepeatingRequest(session, device, reader, ctrl)
                }

                override fun onConfigureFailed(session: CameraCaptureSession) {
                    Log.e(tag, "Failed to configure Camera2 session for ${size.width}x${size.height}")
                }
            },
            cameraHandler
        )
    }

    private fun updateRepeatingRequest(
        session: CameraCaptureSession,
        device: CameraDevice,
        reader: ImageReader,
        ctrl: BridgeControls
    ) {
        val builder = device.createCaptureRequest(CameraDevice.TEMPLATE_RECORD).apply {
            addTarget(reader.surface)
            set(CaptureRequest.JPEG_QUALITY, 85.toByte())

            // Target FPS range (sacrificing FPS to keep high resolution crisp & within thermal budget)
            val fps = ctrl.fps.coerceIn(5, 30)
            set(CaptureRequest.CONTROL_AE_TARGET_FPS_RANGE, Range(fps, fps))

            // Digital Zoom via SCALER_CROP_REGION (1.0x - 4.0x)
            activeArraySize?.let { sensor ->
                val z = ctrl.zoom.coerceIn(1.0, 4.0)
                val cropW = (sensor.width() / z).toInt()
                val cropH = (sensor.height() / z).toInt()
                val left = (sensor.width() - cropW) / 2
                val top = (sensor.height() - cropH) / 2
                set(CaptureRequest.SCALER_CROP_REGION, Rect(left, top, left + cropW, top + cropH))
            }

            // Focus Lock (AF)
            if (ctrl.focusLock) {
                set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_AUTO)
                set(CaptureRequest.CONTROL_AF_TRIGGER, CaptureRequest.CONTROL_AF_TRIGGER_START)
            } else {
                set(CaptureRequest.CONTROL_AF_MODE, CaptureRequest.CONTROL_AF_MODE_CONTINUOUS_VIDEO)
                set(CaptureRequest.CONTROL_AF_TRIGGER, CaptureRequest.CONTROL_AF_TRIGGER_CANCEL)
            }

            // Exposure Lock (AE)
            set(CaptureRequest.CONTROL_AE_LOCK, ctrl.exposureLock)
        }
        session.setRepeatingRequest(builder.build(), null, cameraHandler)
    }

    private fun applyControls(updated: BridgeControls) {
        val prev = currentControls.getAndSet(updated)
        cameraHandler.post {
            val device = cameraDevice ?: return@post
            val session = captureSession
            val reader = imageReader
            if (prev.resolution != updated.resolution || prev.width != updated.width || prev.height != updated.height || session == null || reader == null) {
                createSessionForControls(updated)
            } else {
                updateRepeatingRequest(session, device, reader, updated)
            }
        }
    }

    private fun closeCamera() {
        captureSession?.close()
        captureSession = null
        cameraDevice?.close()
        cameraDevice = null
        imageReader?.close()
        imageReader = null
    }
}
