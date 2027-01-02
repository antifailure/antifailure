package dev.antifailure.probe;

import android.app.Activity;
import android.os.Bundle;
import android.view.Gravity;
import android.view.ViewGroup;
import android.widget.ArrayAdapter;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ListView;
import android.widget.TextView;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;

/** The Android half of the mobile probe app.
 *
 * Email, Sign In and Delete Account carry the same accessible names as the iOS
 * half, so one workflow sentence drives both and a difference in the verdict is
 * a difference in the driver. Each has an explicit content description, because
 * that is what a screen reader reads.
 *
 * Check Connection and Open Report are only here. The first proves that the app
 * reaches the environment: the sentence it shows lives on the server and
 * nowhere in this file. The second crashes.
 */
public class MainActivity extends Activity {
  /** The intent extra that carries the address of the environment. */
  private static final String BASE_URL_EXTRA = "AF_BASE_URL";

  private TextView greeting;

  @Override
  protected void onCreate(Bundle state) {
    super.onCreate(state);
    LinearLayout root = new LinearLayout(this);
    root.setOrientation(LinearLayout.VERTICAL);
    root.setGravity(Gravity.CENTER);
    root.setPadding(16, 16, 16, 16);

    final EditText email = new EditText(this);
    email.setHint("Email");
    email.setContentDescription("Email");
    email.setSingleLine(true);
    root.addView(email, new LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    greeting = new TextView(this);
    // Remembered between launches, the way a real session is, so a workflow that
    // starts on somebody else's sign in can be seen.
    show(getPreferences(MODE_PRIVATE).getBoolean("signedIn", false)
        ? "Welcome back" : "You are signed out");
    greeting.setGravity(Gravity.CENTER);

    Button signIn = new Button(this);
    signIn.setText("Sign In");
    signIn.setContentDescription("Sign In");
    signIn.setOnClickListener(v -> {
      // The signed in state is the whole point of the probe: it is what an
      // expectation can be met by, and what a deliberately wrong expectation
      // must fail against.
      getPreferences(MODE_PRIVATE).edit().putBoolean("signedIn", true).apply();
      show("Welcome back");
    });
    root.addView(signIn, new LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    // The failure path, matching the iOS half. A driver that can only show a
    // workflow passing has proved half of what matters: the job is to say no
    // about an application that is broken. "Something went wrong" is one of
    // the sentences runner/src/workflow.ts recognises as a screen showing a
    // failure instead of a result, which is what turns an unmatched
    // expectation from "nothing was proved" into "this did not work".
    Button deleteAccount = new Button(this);
    deleteAccount.setText("Delete Account");
    deleteAccount.setContentDescription("Delete Account");
    deleteAccount.setOnClickListener(v ->
      show("Something went wrong. Please try again."));
    root.addView(deleteAccount, new LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    // Asks the environment the run handed the app a question, so a run proves
    // that the address arrived and that the app can reach it. The request runs
    // off the UI thread, which must keep drawing.
    //
    // Built as a row holding some text, with no description of its own, because
    // that is what a Compose or a React Native button is on a device. A driver
    // that only knows android.widget.Button finds nothing to press in one.
    LinearLayout checkConnection = new LinearLayout(this);
    checkConnection.setClickable(true);
    checkConnection.setGravity(Gravity.CENTER);
    checkConnection.setPadding(48, 48, 48, 48);
    TextView label = new TextView(this);
    label.setText("Check Connection");
    checkConnection.addView(label);
    checkConnection.setOnClickListener(v -> {
      final String base = baseURL();
      if (base == null || base.trim().isEmpty()) {
        show("No environment address was given.");
        return;
      }
      final String url = base.trim().replaceAll("/+$", "") + "/message";
      new Thread(() -> {
        final String shown = fetch(url);
        runOnUiThread(() -> show(shown));
      }).start();
    });
    root.addView(checkConnection, new LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    // A list longer than the screen. Android only builds the rows it is showing,
    // so the last one does not exist until somebody scrolls to it.
    Button openTransfers = new Button(this);
    openTransfers.setText("Open Transfers");
    openTransfers.setOnClickListener(v -> {
      String[] rows = new String[60];
      for (int i = 0; i < rows.length - 1; i++) rows[i] = "Transfer " + (i + 1);
      rows[rows.length - 1] = "Opening balance 100.00";
      ListView list = new ListView(this);
      list.setAdapter(new ArrayAdapter<>(this, android.R.layout.simple_list_item_1, rows));
      setContentView(list);
    });
    root.addView(openTransfers, new LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    // Stops the application the way a bug does. What is left on the screen
    // afterwards is the phone's home screen, which looks perfectly healthy.
    Button openReport = new Button(this);
    openReport.setText("Open Report");
    openReport.setOnClickListener(v -> {
      throw new IllegalStateException("the report has no rows");
    });
    root.addView(openReport, new LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    root.addView(greeting, new LinearLayout.LayoutParams(
        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

    setContentView(root);
  }

  /** baseURL is the environment address this app was launched with. */
  private String baseURL() {
    if (getIntent() == null) return null;
    return getIntent().getStringExtra(BASE_URL_EXTRA);
  }

  /** show puts one line on the screen, as text and as a content description. */
  private void show(String text) {
    greeting.setText(text);
    greeting.setContentDescription(text);
  }

  /** fetch asks the environment for its message and answers what to show.
   *
   * The timeouts are deliberately short: a workflow that hangs on a silent
   * server is a workflow the driver judges on a screen that never changes, and
   * five seconds is long enough for an environment on the same machine. */
  private static String fetch(String url) {
    HttpURLConnection connection = null;
    try {
      URL endpoint = new URL(url);
      if (!"127.0.0.1".equals(endpoint.getHost()) || endpoint.getUserInfo() != null ||
          !("http".equals(endpoint.getProtocol()) || "https".equals(endpoint.getProtocol()))) {
        return "Only the local test server is allowed.";
      }
      connection = (HttpURLConnection) endpoint.openConnection(java.net.Proxy.NO_PROXY);
      connection.setInstanceFollowRedirects(false);
      connection.setConnectTimeout(5000);
      connection.setReadTimeout(5000);
      connection.setRequestMethod("GET");
      int status = connection.getResponseCode();
      if (status != 200) {
        return "Something went wrong. The environment answered " + status + ".";
      }
      StringBuilder body = new StringBuilder();
      try (BufferedReader reader = new BufferedReader(
          new InputStreamReader(connection.getInputStream(), StandardCharsets.UTF_8))) {
        String line;
        while ((line = reader.readLine()) != null) body.append(line).append('\n');
      }
      return body.toString().trim();
    } catch (Exception err) {
      return "Something went wrong. The test server did not answer.";
    } finally {
      if (connection != null) connection.disconnect();
    }
  }
}
