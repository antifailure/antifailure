import "./hello.css";

/** The robot on "Explain like I'm 5", from head to feet. It waves and says hi once: see hello.css. */
export function Hello() {
  return (
    <span className="hello" aria-hidden="true">
      <svg viewBox="0 0 1400 2278" stroke="#2f3f37" strokeWidth="44" strokeLinejoin="round">
        <g className="bot">
          <g>
            <path fill="#0a0e0c" d="M654 1917L654 1606L853 1784L853 2095z"/>
            <path fill="#161c18" d="M654 1606L924 1511L1123 1690L853 1784z"/>
            <path fill="#0f1511" d="M853 2095L1123 2000L1123 1690L853 1784z"/>
            <path fill="#0a0e0c" d="M256 2056L256 1745L455 1923L455 2234z"/>
            <path fill="#161c18" d="M256 1745L527 1651L725 1829L455 1923z"/>
            <path fill="#0f1511" d="M455 2234L725 2139L725 1829L455 1923z"/>
            <path fill="#2d9505" d="M1034 1448L1034 920L1173 1045L1173 1573z"/>
            <path fill="#3ab607" d="M1034 920L1177 870L1316 994L1173 1045z"/>
            <path fill="#36a907" d="M1173 1573L1316 1523L1316 994L1173 1045z"/>
            <path fill="#2d9505" d="M147 1808L147 1094L405 1325L405 2040z"/>
            <path fill="#3ab607" d="M147 1094L974 804L1232 1036L405 1325z"/>
            <path fill="#36a907" d="M405 2040L1232 1751L1232 1036L405 1325z"/>
          </g>
          <g className="arm">
            <path fill="#2d9505" d="M63 1788L63 1228L203 1353L203 1912z"/>
            <path fill="#3ab607" d="M63 1228L207 1178L346 1303L203 1353z"/>
            <path fill="#36a907" d="M203 1912L346 1862L346 1303L203 1353z"/>
          </g>
          <g>
            <path fill="#86b68b" d="M44 1080L44 428L401 748L401 1401z"/>
            <path fill="#a2dea9" d="M44 428L998 94L1356 414L401 748z"/>
            <path fill="#97ce9e" d="M401 1401L1356 1067L1356 414L401 748z"/>
            <path fill="#0a0e0c" d="M497 1274L497 855L509 866L509 1285z"/>
            <path fill="#161c18" d="M497 855L1260 588L1272 598L509 866z"/>
            <path fill="#0f1511" d="M509 1285L1272 1018L1272 598L509 866z"/>
          </g>
          <g className="eyes">
            <path fill="#2d9505" d="M986 978L986 807L998 818L998 989z"/>
            <path fill="#3ab607" d="M986 807L1129 757L1141 768L998 818z"/>
            <path fill="#36a907" d="M998 989L1141 939L1141 768L998 818z"/>
            <path fill="#2d9505" d="M636 1101L636 930L648 940L648 1111z"/>
            <path fill="#3ab607" d="M636 930L779 880L791 890L648 940z"/>
            <path fill="#36a907" d="M648 1111L791 1061L791 890L648 940z"/>
          </g>
          <g>
            <path fill="#0a0e0c" d="M632 420L632 265L676 304L676 459z"/>
            <path fill="#161c18" d="M632 265L702 240L746 279L676 304z"/>
            <path fill="#0f1511" d="M676 459L746 435L746 279L676 304z"/>
            <path fill="#2d9505" d="M532 250L532 110L651 217L651 357z"/>
            <path fill="#3ab607" d="M532 110L723 44L842 150L651 217z"/>
            <path fill="#36a907" d="M651 357L842 290L842 150L651 217z"/>
          </g>
        </g>
      </svg>
      <i>Hi!</i>
    </span>
  );
}
