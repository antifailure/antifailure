package dev.antifailure.orders;

import android.app.Activity;
import android.os.Bundle;
import android.widget.Button;
import android.widget.TextView;

import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.FutureTask;
import java.util.concurrent.TimeUnit;

public class MainActivity extends Activity {
    private String runId;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        String[] ids = getFilesDir().list((dir, name) -> name.matches("run-[a-f0-9]{32}"));
        if (ids == null || ids.length != 1) {
            show("Missing checkout identity");
            return;
        }
        runId = ids[0].substring(4);
        Button review = new Button(this);
        review.setText("Review basket");
        review.setAllCaps(false);
        review.setOnClickListener(v -> {
            Button order = new Button(this);
            order.setText("Place order");
            order.setAllCaps(false);
            order.setOnClickListener(button -> {
                button.setEnabled(false);
                submit();
            });
            setContentView(order);
        });
        setContentView(review);
    }

    private boolean mode(String name) {
        return new File(getFilesDir(), name).exists();
    }

    private void submit() {
        FutureTask<Void> post = new FutureTask<>(() -> {
            if (!mode("missing")) {
                request("/ready", null);
                request("/orders", mode("wrong") ? "sku=demo-blue" : "sku=demo-red");
                if (mode("duplicate")) request("/orders", "sku=demo-red");
            }
            return null;
        });
        new Thread(post).start();
        // Keep this local fixture's tap and receipt one UI update. The driver
        // reads the screen immediately after a tap, before asynchronous work settles.
        try {
            post.get(1, TimeUnit.SECONDS);
            // Deliberately show the same receipt even when the order was never sent.
            show("Order received");
        } catch (Exception e) {
            post.cancel(true);
            show("Could not reach the test shop");
        }
    }

    private void show(String message) {
        TextView receipt = new TextView(this);
        receipt.setText(message);
        setContentView(receipt);
    }

    private void request(String path, String body) throws IOException {
        // Android emulator alias for the host loopback, not a public endpoint.
        URL url = new URL("http://10.0.2.2:46000" + path);
        HttpURLConnection c = (HttpURLConnection) url.openConnection();
        try {
            c.setInstanceFollowRedirects(false);
            c.setConnectTimeout(2000);
            c.setReadTimeout(2000);
            if (body != null) {
                c.setRequestMethod("POST");
                c.setRequestProperty("X-Checkout-Run", runId);
                c.setDoOutput(true);
                try (OutputStream out = c.getOutputStream()) {
                    out.write(body.getBytes(StandardCharsets.UTF_8));
                }
            }
            if (c.getResponseCode() != 200 ||
                    (body == null && !"android-orders".equals(c.getHeaderField("X-Example")))) {
                throw new IOException();
            }
        } finally {
            c.disconnect();
        }
    }
}
