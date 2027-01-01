package dev.antifailure.probe;

import android.app.Activity;
import android.content.SharedPreferences;
import android.os.Bundle;
import android.util.Log;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/** A saved order survives a process restart. Only a clean copy can order again. */
public class FulfillmentActivity extends Activity {
  @Override
  protected void onCreate(Bundle state) {
    super.onCreate(state);
    SharedPreferences orders = getPreferences(MODE_PRIVATE);
    String previous = orders.getString("choice", "none");
    boolean repaired = getIntent().getBooleanExtra("repaired", false);
    String run = getIntent().getStringExtra("run");
    LinearLayout root = new LinearLayout(this);
    root.setOrientation(LinearLayout.VERTICAL);
    for (String choice : new String[]{"Pickup", "Delivery"}) {
      Button button = new Button(this);
      button.setText(choice);
      button.setContentDescription(choice);
      button.setOnClickListener(v -> {
        if (!orders.edit().putString("choice", choice).commit()) {
          throw new IllegalStateException("Could not save order");
        }
        String result = !previous.equals("none") ? "Already ordered"
            : choice.equals("Delivery") && !repaired ? "Delivery unavailable" : "Order confirmed";
        Log.i("AFOrder", run + " previous=" + previous + " choice=" + choice + " result=" + result);
        TextView receipt = new TextView(this);
        receipt.setText(result);
        setContentView(receipt);
      });
      root.addView(button);
    }
    setContentView(root);
  }
}
