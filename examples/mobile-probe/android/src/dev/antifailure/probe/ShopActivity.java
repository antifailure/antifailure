package dev.antifailure.probe;

import android.app.Activity;
import android.os.Bundle;
import android.view.Gravity;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

/** A shop that can show the wrong result after a real button press. */
public class ShopActivity extends Activity {
  @Override
  protected void onCreate(Bundle state) {
    super.onCreate(state);
    LinearLayout shop = new LinearLayout(this);
    shop.setOrientation(LinearLayout.VERTICAL);
    shop.setGravity(Gravity.CENTER);
    action(shop, "Add another", "Items: 2", "Items: 3");
    action(shop, "Apply coupon", "Total: 18", "Total: 20");
    action(shop, "Choose pickup", "Delivery: pickup", "Delivery: shipping");
    action(shop, "Place order", "Orders: 1", "Orders: 2");
    action(shop, "Cancel order", "Order cancelled", "Order still active");
    setContentView(shop);
  }

  private void action(LinearLayout shop, String label, String correct, String broken) {
    Button button = new Button(this);
    button.setText(label);
    button.setAllCaps(false);
    button.setOnClickListener(v -> {
      TextView receipt = new TextView(this);
      receipt.setGravity(Gravity.CENTER);
      receipt.setTextSize(24);
      receipt.setText(getIntent().getBooleanExtra("broken", false) ? broken : correct);
      setContentView(receipt);
    });
    shop.addView(button);
  }
}
