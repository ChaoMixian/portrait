package com.wails.app;

import android.app.*;
import android.content.Intent;
import android.net.VpnService;
import android.os.Build;
import android.os.ParcelFileDescriptor;
import android.system.OsConstants;
import java.io.File;
import org.json.JSONObject;

public class PortraitVPN extends VpnService {
    static { System.loadLibrary("wails"); }
    private static native void nativeStart(String dir);
    private static native void nativeStop();
    private static native void nativeRetry();
    private static native String nativeRequest();
    private static native String nativeError();
    private static native void nativeReject(long id, String message);
    private static native boolean nativeAttach(long id, int fd);
    private static final Object ENGINE_LOCK = new Object();
    private volatile boolean running;
    private Thread worker;
    private long lastRequest;
    private static final String CHANNEL = "portrait-mesh";

    @Override public synchronized int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && "io.portrait.STOP".equals(intent.getAction())) {
            running = false;
            stopSelf();
            return START_NOT_STICKY;
        }
        if (Build.VERSION.SDK_INT >= 26) {
            getSystemService(NotificationManager.class).createNotificationChannel(
                new NotificationChannel(CHANNEL, "Portrait mesh", NotificationManager.IMPORTANCE_LOW));
        }
        updateNotification("Mesh service is running");
        if (!running && worker == null) {
            running = true;
            worker = new Thread(this::runMesh, "portrait-vpn");
            worker.start();
        }
        if (running && worker != null && VpnService.prepare(this) == null) nativeRetry();
        return START_STICKY;
    }
    private void updateNotification(String text) {
        PendingIntent open = PendingIntent.getActivity(this, 0,
            new Intent(this, PortraitActivity.class), PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        PendingIntent stop = PendingIntent.getService(this, 1,
            new Intent(this, PortraitVPN.class).setAction("io.portrait.STOP"), PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder builder = Build.VERSION.SDK_INT >= 26 ? new Notification.Builder(this, CHANNEL) : new Notification.Builder(this);
        startForeground(1, builder.setContentTitle("Portrait").setContentText(text)
            .setSmallIcon(android.R.drawable.stat_sys_upload_done).setOngoing(true)
            .setContentIntent(open).addAction(android.R.drawable.ic_menu_close_clear_cancel, "Disconnect", stop).build());
    }
    private void runMesh() {
      synchronized (ENGINE_LOCK) {
        try {
            File dir = new File(getFilesDir(), "mesh");
            nativeStart(dir.getAbsolutePath());
            while (running) {
                JSONObject request = new JSONObject(nativeRequest());
                long id = request.getLong("ID");
                if (id != 0 && id != lastRequest) {
                    lastRequest = id;
                    try {
                        if (VpnService.prepare(this) != null) throw new IllegalStateException("Open Portrait and allow VPN permission");
                        Builder vpn = new Builder().setSession("Portrait")
                            .setMtu(request.getInt("MTU"))
                            .addAddress(request.getString("Address"), request.getInt("Prefix"))
                            .addRoute(request.getString("Route"), request.getInt("Prefix"))
                            .allowFamily(OsConstants.AF_INET6)
                            .addDisallowedApplication(getPackageName());
                        if (Build.VERSION.SDK_INT >= 29) vpn.setMetered(false);
                        ParcelFileDescriptor tunnel = vpn.establish();
                        if (tunnel == null) throw new IllegalStateException("System VPN permission was revoked");
                        // Go owns and closes the detached descriptor, including stale requests.
                        nativeAttach(id, tunnel.detachFd());
                        tunnel.close();
                    } catch (Exception error) {
                        nativeReject(id, error.toString());
                        updateNotification(error.getMessage());
                    }
                }
                String error = nativeError();
                if (!error.isEmpty()) { updateNotification(error); break; }
                Thread.sleep(100);
            }
        } catch (Exception error) {
            updateNotification(error.toString());
        } finally {
            nativeStop();
            running = false;
            worker = null;
            stopSelf();
        }
    }
    }
    @Override public void onRevoke() { running = false; stopSelf(); super.onRevoke(); }
    @Override public void onDestroy() { running = false; super.onDestroy(); }
}
