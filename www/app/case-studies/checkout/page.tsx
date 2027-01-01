import { SiteLayout } from "@/components/layout/SiteLayout";
import { Board, Cell, Go, Section, StackPage, Top } from "@/components/stack/kit";
import { PageJsonLd } from "@/lib/jsonld";
import { pageMetadata } from "@/lib/seo";

const path = "/case-studies/checkout";
const repo = "https://github.com/antifailure/antifailure";
const revision = "bf2429980df58d0dd2581255aeca834e37d6283d";

export const metadata = pageMetadata(path);

export default function Page() {
  return (
    <SiteLayout overlay={false}>
      <PageJsonLd path={path} />
      <StackPage>
        <Top
          title="One click, two orders"
          lead="We deliberately broke a checkout so it saved the same order twice. The browser test still passed. This was a local demo with made-up orders, not a customer incident."
          actions={<Go line to="/case-studies">All case studies</Go>}
        >
          <Board>
            <div className="two">
              <Cell mode="Original checkout" tone="with" title="Ready to merge"
                text="One click on Place order. The page said “Order confirmed”. Postgres saved one order." />
              <Cell mode="Broken checkout" tone="stop" title="Not ready to merge"
                text="One click on Place order. The page said “Order confirmed”. Postgres saved two orders." />
            </div>
          </Board>
        </Top>
        <Section
          tint
          id="count"
          title="What the page couldn’t tell us"
          lead="The broken checkout wrote two rows in a single database request. Both versions showed the same message as soon as the database accepted the request."
        >
          <Board>
            <div className="two">
              <Cell
                title="Count only this checkout’s orders"
                text="Checkout 42 started with no orders. After the click, Antifailure ran this query. It returns nothing if there’s exactly one order. Otherwise it returns the count, even if that count is zero."
              />
              <pre className="shell"><code>{`SELECT count(*) AS orders_saved
FROM orders WHERE checkout_id = 42
HAVING count(*) <> 1;`}</code></pre>
            </div>
          </Board>
        </Section>
        <Section
          id="run"
          title="Try both versions"
          lead="Use Git, Go 1.26 and Node 24 with Docker running. These commands fetch the version we tested and install Chromium. The browser clicks Place order once per test, five times per version, each time with a fresh database."
        >
          <Board>
            <pre className="shell"><code>{`git init checkout-demo &&
cd checkout-demo &&
git fetch ${repo}.git ${revision} &&
git checkout FETCH_HEAD &&
sh examples/checkout/run.sh duplicate &&
sh examples/checkout/run.sh correct`}</code></pre>
            <Cell
              title="Why both tests should pass"
              text="Look for “saved 2 orders instead of one” and “duplicate: not_ready” in the first run. The test passes because Antifailure caught the bug. In the second run, look for “correct: ready”."
            >
              <p className="more">
                <a href={`${repo}/blob/${revision}/examples/checkout/checks.yaml`}>See the browser and database checks</a>
              </p>
            </Cell>
          </Board>
        </Section>
        <Section
          tint
          id="manual"
          title="Click the button yourself"
          lead="From the same folder, run this command. Open the local link it prints and click Place order once within three minutes. Compare the confirmation in your browser with the order count in your terminal."
        >
          <Board>
            <pre className="shell"><code>sh examples/checkout/run.sh manual</code></pre>
            <Cell
              title="What stays on your computer?"
              text="Each run removes its own Postgres container and data volume when the script exits. It keeps the reports in the folder printed after “Reports:”. Once you’ve read them, delete only that folder if you no longer need it."
            />
            <Cell
              title="Ran an earlier version?"
              text="Older runs may have left Docker volumes behind. This version doesn’t remove them. Only delete a volume if you can trace it to a specific demo run. An unused volume can still hold another project’s data."
            />
          </Board>
        </Section>
      </StackPage>
    </SiteLayout>
  );
}
