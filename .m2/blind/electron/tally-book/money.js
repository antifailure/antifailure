const signs = { GBP: '£', EUR: '€', USD: '$' };

function money(amount, currency) {
  return signs[currency] + Number(amount).toFixed(2).replace(/\B(?=(\d{3})+(?!\d))/g, ',');
}

// Accepts 12, 12.50, 12,50, 1,250.00 and 1.250,00. Returns null for anything else.
function readAmount(words) {
  let clean = words.replace(/[£€$\s]/g, '');
  if (!/^\d[\d.,]*$/.test(clean)) return null;
  const mark = clean.match(/[.,](\d{1,2})$/);
  const whole = mark ? clean.slice(0, mark.index) : clean;
  if (!/^\d+$/.test(whole) && !/^\d{1,3}(,\d{3})+$/.test(whole) && !/^\d{1,3}(\.\d{3})+$/.test(whole)) return null;
  clean = whole.replace(/[.,]/g, '') + (mark ? `.${mark[1]}` : '');
  const amount = Number(clean);
  return amount > 0 && amount < 1e7 ? amount : null;
}
