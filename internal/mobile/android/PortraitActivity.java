package com.wails.app;

import android.content.Intent;
import android.net.VpnService;
import android.os.Bundle;
import androidx.core.content.ContextCompat;

public class PortraitActivity extends MainActivity {
    private static final int VPN_CONSENT = 4001;
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        requestVPN();
    }
    @Override protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        if ("io.portrait.CONNECT".equals(intent.getAction()) || Intent.ACTION_VIEW.equals(intent.getAction())) requestVPN();
    }
    private void requestVPN() {
        Intent consent = VpnService.prepare(this);
        if (consent != null) startActivityForResult(consent, VPN_CONSENT);
        else startMesh();
    }
    @Override protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        // Remote tools work even if TUN consent is declined.
        if (request == VPN_CONSENT) startMesh();
    }
    private void startMesh() {
        ContextCompat.startForegroundService(this, new Intent(this, PortraitVPN.class));
    }
}
