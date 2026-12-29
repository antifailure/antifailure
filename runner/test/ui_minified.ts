// Four builds of one small page, minified by esbuild 0.25.12 with
//   esbuild <name>.js --bundle --minify
// people.js:  export const people = (answer) => setTimeout(() => { document.querySelector('#people').textContent = answer.rows.map((row) => row.name).join(', '); });
// teams.js:   the same for #teams
// old calls people({}), both calls teams({}) and people({}), moved has a line before
// people({}), and twice calls people({}) two times. Every call throws
// "Cannot read properties of undefined (reading 'map')" from a function without a name.
export const BUILDS = {
  old: "\"use strict\";(()=>{var e=o=>setTimeout(()=>{document.querySelector(\"#people\").textContent=o.rows.map(t=>t.name).join(\", \")});e({});})();",
  both: "\"use strict\";(()=>{var o=e=>setTimeout(()=>{document.querySelector(\"#people\").textContent=e.rows.map(t=>t.name).join(\", \")});var m=e=>setTimeout(()=>{document.querySelector(\"#teams\").textContent=e.rows.map(t=>t.name).join(\", \")});m({});o({});})();",
  moved: "\"use strict\";(()=>{var e=t=>setTimeout(()=>{document.querySelector(\"#people\").textContent=t.rows.map(o=>o.name).join(\", \")});document.querySelector(\"h1\").title=\"Everything that is open this week\";e({});})();",
  twice: "\"use strict\";(()=>{var e=o=>setTimeout(()=>{document.querySelector(\"#people\").textContent=o.rows.map(t=>t.name).join(\", \")});e({});e({});})();",
} as const;
