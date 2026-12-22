// Ten pages of one ordinary shop, 800 by 500, drawn with big shapes so that
// each is recognised at the size of a stamp. `out` is what the page does once
// its database is gone.
const Bar = ({ w, h = 14, dark }) => <span className={`fw-bar ${dark ? 'is-strong' : ''}`} style={{ width: w, height: h }} />;
const Shell = ({ title, children }) => (
  <div className="fw">
    <div className="fw-nav">
      <b>Fernway</b>
      {[86, 70, 96, 62, 78].map((w) => (
        <Bar key={w} w={w} h={13} />
      ))}
    </div>
    <div className="fw-main">
      {title && <p className="fw-h">{title}</p>}
      {children}
    </div>
  </div>
);
const Rows = ({ n = 5, pic }) => (
  <div className="fw-rows">
    {Array.from({ length: n }, (_, i) => (
      <div key={i}>
        {pic && <i className={`fw-pic is-${pic}`} />}
        <Bar w={[190, 150, 220, 170, 200, 140][i % 6]} dark />
        <Bar w={[120, 90, 110, 130, 80, 100][i % 6]} />
        <Bar w={[64, 52, 70, 58, 66, 48][i % 6]} dark />
      </div>
    ))}
  </div>
);
const Big = ({ children, bad }) => <p className={`fw-big ${bad ? 'is-bad' : ''}`}>{children}</p>;
const BARS = [38, 52, 44, 61, 57, 72, 66, 58, 74, 81, 69, 92, 84, 98];

const Door = ({ title, children }) => (
  <div className="fw fw-door">
    <div>
      <p className="fw-h">{title}</p>
      {children}
    </div>
    <div className="fw-side" />
  </div>
);
const SignIn = ({ out }) => (
  <Door title="Sign in">
    <i className="fw-in" />
    <i className="fw-in" />
    {out && <Big bad>Wrong password</Big>}
    <u>Sign in</u>
  </Door>
);
const Accept = ({ out }) => (
  <Door title="Join the team">
    {out ? (
      <span className="fw-wait" />
    ) : (
      <>
        <i className="fw-in" />
        <i className="fw-in" />
        <u>Join</u>
      </>
    )}
  </Door>
);
const Home = ({ out }) => (
  <Shell title="Today">
    <p className="fw-huge">{out ? '£0' : '£18,240'}</p>
    <svg className="fw-chart" viewBox="0 0 580 230" preserveAspectRatio="none">
      <path d="M0 228H580" />
      {!out && BARS.map((h, i) => <rect key={i} x={i * 42} y={228 - h * 2.2} width="29" height={h * 2.2} />)}
    </svg>
  </Shell>
);
const Orders = ({ out }) => <Shell title="Orders">{out ? <Big>No orders yet</Big> : <Rows n={6} pic="box" />}</Shell>;
const Order = ({ out }) =>
  out ? (
    <div className="fw fw-raw">
      <pre>{'Error: connect\nECONNREFUSED\n10.0.0.4:5432'}</pre>
    </div>
  ) : (
    <Shell title="Order 4182">
      <Rows n={3} pic="plant" />
      <div className="fw-end">
        <s>Refund</s>
        <u>Ship it</u>
      </div>
    </Shell>
  );
const Team = ({ out }) => (
  <Shell title="Team">
    <div className="fw-ask">
      <i className="fw-in">{out ? '' : 'kim@fernway.test'}</i>
      <u>Invite</u>
    </div>
    {out ? <Big>Invitation sent!</Big> : <Rows n={4} pic="face" />}
  </Shell>
);
const Billing = ({ out }) => (
  <Shell title="Billing">
    <div className="fw-plan">
      <p className="fw-huge">{out ? '£NaN' : '£48'}</p>
      <u>Upgrade</u>
    </div>
    <Rows n={3} />
  </Shell>
);
const Checkout = ({ out }) =>
  out ? (
    <div className="fw" />
  ) : (
    <div className="fw fw-shop">
      <div className="fw-half">
        <p className="fw-h">Checkout</p>
        <p className="fw-cut">
          <span data-spot="cut">Alexandria Montgomery</span>
        </p>
        <div className="fw-rows">
          <div>
            <i className="fw-pic is-plant" />
            <span>Jade plant</span>
            <span>£18</span>
          </div>
          <div>
            <i className="fw-pic is-box" />
            <span>Clay pot</span>
            <span>£24</span>
          </div>
        </div>
        <p className="fw-sum">
          Total <b data-spot="sum">£52</b>
        </p>
      </div>
      <div className="fw-half">
        <i className="fw-in" />
        <i className="fw-in" />
        <u data-spot="pay">Pay</u>
        <p className="fw-pale">
          <span data-spot="pale">Ships on Monday</span>
        </p>
      </div>
    </div>
  );
const Search = ({ out }) => (
  <Shell title="Customers">
    {out ? (
      <div className="fw-true">
        <Big>We can’t load this right now</Big>
        <u>Try again</u>
      </div>
    ) : (
      <Rows n={6} pic="face" />
    )}
  </Shell>
);
const Settings = ({ out }) => (
  <Shell title="Settings">
    <div className="fw-form">
      {[150, 110, 170].map((w, i) => (
        <div key={w}>
          <Bar w={w} dark />
          <span className={`fw-switch ${i === 1 ? 'is-off' : ''}`} />
        </div>
      ))}
    </div>
    {out ? <Big>Saved!</Big> : <u>Save</u>}
  </Shell>
);

export const PAGES = {
  signin: { path: '/sign-in', View: SignIn, lie: 'Blames you' },
  home: { path: '/', View: Home, lie: 'Zero sales?' },
  orders: { path: '/orders', View: Orders, lie: 'Lost orders?' },
  order: { path: '/orders/4182', View: Order, lie: 'Crashed' },
  accept: { path: '/join', View: Accept, lie: 'Stuck' },
  team: { path: '/team', View: Team, lie: 'Never sent' },
  billing: { path: '/billing', View: Billing, lie: 'Broken price' },
  checkout: { path: '/checkout', View: Checkout, lie: 'Blank' },
  search: { path: '/customers', View: Search, lie: 'Honest', honest: true },
  settings: { path: '/settings', View: Settings, lie: 'Never saved' },
};
