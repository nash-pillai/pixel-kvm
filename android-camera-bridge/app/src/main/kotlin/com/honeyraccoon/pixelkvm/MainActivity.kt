package com.honeyraccoon.pixelkvm

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Bundle
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import androidx.appcompat.app.AppCompatActivity
import androidx.core.app.ActivityCompat
import androidx.core.content.ContextCompat

/**
 * Minimal launcher activity to request CAMERA permission and start/stop CameraBridgeService.
 */
class MainActivity : AppCompatActivity() {

    private val reqCamera = 100

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        val status = TextView(this).apply {
            text = "Pixel KVM Camera2 Bridge\nBinds localhost:18080 (rear camera, resolution-first)"
            setPadding(32, 48, 32, 32)
        }
        val startBtn = Button(this).apply {
            text = "Start Camera Bridge"
            setOnClickListener { ensurePermissionAndStart() }
        }
        val stopBtn = Button(this).apply {
            text = "Stop Camera Bridge"
            setOnClickListener {
                stopService(Intent(this@MainActivity, CameraBridgeService::class.java))
            }
        }

        val layout = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(32, 32, 32, 32)
            addView(status)
            addView(startBtn)
            addView(stopBtn)
        }
        setContentView(layout)
    }

    private fun ensurePermissionAndStart() {
        if (ContextCompat.checkSelfPermission(this, Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) {
            ActivityCompat.requestPermissions(this, arrayOf(Manifest.permission.CAMERA), reqCamera)
            return
        }
        startForegroundService(Intent(this, CameraBridgeService::class.java))
    }

    override fun onRequestPermissionsResult(requestCode: Int, permissions: Array<out String>, grantResults: IntArray) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        if (requestCode == reqCamera && grantResults.firstOrNull() == PackageManager.PERMISSION_GRANTED) {
            startForegroundService(Intent(this, CameraBridgeService::class.java))
        }
    }
}
