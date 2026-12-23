const { variantB } = window.tally;
const screen = document.getElementById('screen');
const status = document.getElementById('status');

// Small helpers

function el(tag, props = {}, ...kids) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(props)) {
    if (name.startsWith('on')) node.addEventListener(name.slice(2), value);
    else if (name in node) node[name] = value;
    else node.setAttribute(name, value);
  }
  node.append(...kids.filter((kid) => kid !== null && kid !== undefined));
  return node;
}

const say = (words) => { status.textContent = words; };
const pad = (n) => String(n).padStart(2, '0');
const dayKey = (date) => `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`;
const thisMonth = () => dayKey(new Date()).slice(0, 7);
const dayWords = (key) => new Date(`${key}T12:00:00`).toLocaleDateString('en-GB', { day: 'numeric', month: 'short' });
const monthWords = (key) => new Date(`${key}-01T12:00:00`).toLocaleDateString('en-GB', { month: 'long', year: 'numeric' });
const total = (list) => list.reduce((sum, expense) => sum + Number(expense.amount), 0);

function moveMonth(key, by) {
  const [year, number] = key.split('-').map(Number);
  return dayKey(new Date(year, number - 1 + by, 1)).slice(0, 7);
}

function field(words, input) {
  return el('label', {}, words, input);
}

function choose(name, options, value) {
  const select = el('select', { name }, ...options.map((option) => el('option', { value: option }, option)));
  select.value = value;
  return select;
}

function dialog(title, ...content) {
  const id = `title${Date.now()}`;
  const box = el('dialog', { 'aria-labelledby': id }, el('h2', { id }, title), ...content);
  box.addEventListener('close', () => box.remove());
  document.body.append(box);
  box.showModal();
  return box;
}

// The book

let book;
let month = thisMonth();

function starter() {
  const at = (days) => {
    const date = new Date();
    date.setDate(date.getDate() - days);
    return dayKey(date);
  };
  const rows = [
    [0, 4.2, 'Corner Bakery', 'Food', 'Card'], [1, 38.75, 'Greenway Market', 'Food', 'Card'],
    [2, 12, 'City Buses', 'Travel', 'Cash'], [4, 64.5, 'Northern Power', 'Home', 'Bank transfer'],
    [6, 9.99, 'Film night', 'Fun', 'Card'], [9, 27.4, 'Greenway Market', 'Food', 'Card'],
    [13, 85, 'Train to Leeds', 'Travel', 'Card'], [20, 16.3, 'Hill Pharmacy', 'Other', 'Cash'],
    [33, 41.1, 'Greenway Market', 'Food', 'Card'], [36, 22, 'Swimming', 'Fun', 'Cash'],
  ];
  return {
    expenses: rows.map(([days, amount, payee, category, method], i) => ({ id: i + 1, day: at(days), amount, payee, category, method, note: '' })),
    categories: ['Food', 'Travel', 'Home', 'Fun', 'Other'],
    currency: 'GBP',
    budget: 400,
  };
}

async function keep() {
  try {
    await window.tally.save(book);
    return true;
  } catch {
    say('The book could not be written to disk. Check that there is free space, then save again.');
    return false;
  }
}

// Navigation

function show(name, title, ...content) {
  for (const button of document.querySelectorAll('nav button')) {
    if (button.dataset.screen === name) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  }
  const heading = el('h1', { tabIndex: -1 }, title);
  screen.className = '';
  screen.replaceChildren(heading, ...content);
  screen.scrollTop = 0;
  heading.focus();
}

const screens = { expenses: showExpenses, report: showReport, categories: showCategories, settings: showSettings };
for (const button of document.querySelectorAll('nav button')) {
  button.addEventListener('click', () => {
    say('');
    screens[button.dataset.screen]();
  });
}

function monthBar(again) {
  const go = (by) => () => {
    month = moveMonth(month, by);
    again();
  };
  return [
    el('button', { type: 'button', onclick: go(-1) }, 'Earlier month'),
    el('button', { type: 'button', onclick: go(1) }, 'Later month'),
  ];
}

const inMonth = () => book.expenses.filter((expense) => expense.day.startsWith(month));

// Expenses

function showExpenses() {
  const list = inMonth().sort((a, b) => b.day.localeCompare(a.day) || b.id - a.id);
  const spent = total(list);
  show('expenses', monthWords(month),
    el('div', { className: 'row' }, ...monthBar(showExpenses),
      el('button', { type: 'button', className: 'main far', onclick: () => showForm() }, 'Add expense')),
    el('p', {}, el('strong', {}, money(spent, book.currency)), book.budget
      ? ` spent of a ${money(book.budget, book.currency)} budget${spent > book.budget ? ', over budget' : ''}` : ' spent'),
    list.length
      ? el('table', {},
        el('thead', {}, el('tr', {}, ...['Day', 'Paid to', 'Category'].map((words) => el('th', { scope: 'col' }, words)),
          el('th', { scope: 'col', className: 'sum' }, 'Amount'), el('th', { scope: 'col' }, 'Change'))),
        el('tbody', {}, ...list.map((expense) => el('tr', {},
          el('td', {}, dayWords(expense.day)),
          el('td', {}, expense.payee),
          el('td', {}, expense.category),
          el('td', { className: 'sum' }, money(expense.amount, book.currency)),
          el('td', {}, el('button', { type: 'button', 'aria-label': `Edit ${expense.payee}, ${dayWords(expense.day)}`, onclick: () => showForm(expense) }, 'Edit'))))))
      : el('p', { className: 'quiet' }, 'Nothing written down for this month.'));
}

const drafts = {};

function showForm(expense) {
  say('');
  const slot = expense ? expense.id : 'new';
  const draft = (drafts[slot] ??= expense
    ? { ...expense, amount: Number(expense.amount).toFixed(2) }
    : { day: dayKey(new Date()), amount: '', payee: '', category: book.categories[0], method: 'Card', note: '' });
  if (!book.categories.includes(draft.category)) draft.category = 'Other';
  const problem = el('p', { className: 'alarm', role: 'alert' });
  const form = el('form', { noValidate: true },
    el('div', { className: 'pair' },
      field('Amount', el('input', { name: 'amount', inputMode: 'decimal', value: draft.amount, maxLength: 14 })),
      field('Day', el('input', { name: 'day', type: 'date', value: draft.day }))),
    field('Paid to', el('input', { name: 'payee', value: draft.payee, maxLength: 80 })),
    field('Category', choose('category', book.categories, draft.category)),
    field('Paid with', choose('method', ['Card', 'Cash', 'Bank transfer'], draft.method)),
    field('Note', el('textarea', { name: 'note', rows: 4, value: draft.note, maxLength: 500 })),
    problem,
    el('div', { className: 'row' },
      el('button', { type: 'submit', className: 'main' }, 'Save expense'),
      el('button', { type: 'button', onclick: showExpenses }, 'Back to expenses'),
      expense ? el('button', { type: 'button', className: 'far', onclick: () => remove(expense) }, 'Delete expense') : null));
  const hold = () => {
    for (const name of ['amount', 'day', 'payee', 'category', 'method', 'note']) draft[name] = form.elements[name].value;
  };
  form.addEventListener('input', hold);
  form.addEventListener('change', hold);
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    hold();
    const amount = variantB ? Number(draft.amount) : readAmount(draft.amount);
    problem.textContent = !draft.amount.trim() ? 'Write down how much it was.'
      : amount === null || amount <= 0 ? 'The amount has to be a number above zero, for example 12.50.'
        : !draft.day ? 'Choose the day.'
          : !draft.payee.trim() ? 'Write down who was paid.' : '';
    if (problem.textContent) return;
    const ready = { ...draft, amount, payee: draft.payee.trim(), note: draft.note.trim() };
    if (expense) Object.assign(expense, ready);
    else book.expenses.push({ id: Math.max(0, ...book.expenses.map((other) => other.id)) + 1, ...ready });
    delete drafts[slot];
    month = ready.day.slice(0, 7);
    showExpenses();
    if (await keep()) say(`${ready.payee} is saved.`);
  });
  show('expenses', expense ? 'Edit expense' : 'Add expense', form);
  if (variantB) screen.className = 'fixed';
}

function remove(expense) {
  const box = dialog('Delete this expense?',
    el('p', {}, `${money(expense.amount, book.currency)} to ${expense.payee} on ${dayWords(expense.day)}. This cannot be undone.`),
    el('div', { className: 'row', style: 'margin:0' },
      el('button', {
        type: 'button', className: 'main', onclick: async () => {
          book.expenses = book.expenses.filter((other) => other.id !== expense.id);
          delete drafts[expense.id];
          box.close();
          showExpenses();
          if (await keep()) say('The expense is deleted.');
        },
      }, 'Delete'),
      el('button', { type: 'button', onclick: () => box.close() }, 'Keep it')));
}

// Report

const sheetInk = '#33302c';

function sums() {
  const list = inMonth();
  return book.categories
    .map((name) => ({ name, sum: total(list.filter((expense) => expense.category === name)) }))
    .filter((line) => line.sum !== 0)
    .sort((a, b) => b.sum - a.sum);
}

function showReport() {
  const lines = sums();
  const most = Math.max(...lines.map((line) => line.sum));
  const ink = variantB ? `color:${sheetInk}` : '';
  show('report', `Report for ${monthWords(month)}`,
    el('div', { className: 'row' }, ...monthBar(showReport),
      lines.length ? el('button', { type: 'button', className: 'far', onclick: showSheet }, 'Summary sheet') : null),
    lines.length
      ? el('div', {}, ...lines.map((line) => el('div', { className: 'bar', style: ink },
        el('span', {}, line.name),
        el('div', { className: 'track', 'aria-hidden': 'true' }, el('div', { className: 'fill', style: `width:${(100 * line.sum) / most}%` })),
        el('span', { className: 'sum' }, money(line.sum, book.currency)))))
      : el('p', { className: 'quiet' }, 'Nothing written down for this month.'));
}

function showSheet() {
  const lines = sums();
  const all = money(total(inMonth()), book.currency);
  const note = el('p', { role: 'status', className: 'quiet' });
  const close = () => {
    sheet.remove();
    document.removeEventListener('keydown', onKey);
    for (const part of [screen, document.querySelector('header'), status]) part.inert = false;
    screen.querySelector('h1').focus();
  };
  const onKey = (event) => {
    if (event.key === 'Escape') close();
  };
  const words = [`Expenses for ${monthWords(month)}`, ...lines.map((line) => `${line.name}: ${money(line.sum, book.currency)}`), `Total: ${all}`].join('\n');
  const heading = el('h1', { tabIndex: -1 }, `Expenses for ${monthWords(month)}`);
  const sheet = el('section', { className: 'sheet', 'aria-label': 'Summary sheet' }, el('div', {},
    heading,
    el('table', {}, el('tbody', {},
      ...lines.map((line) => el('tr', {}, el('td', {}, line.name), el('td', { className: 'sum' }, money(line.sum, book.currency)))),
      el('tr', {}, el('td', {}, el('strong', {}, 'Total')), el('td', { className: 'sum' }, el('strong', {}, all))))),
    el('div', { className: 'row', style: 'margin-top:20px' },
      el('button', {
        type: 'button', onclick: async () => {
          try {
            await window.tally.copy(words);
            note.textContent = `Copied at ${new Date().toLocaleTimeString('en-GB')}. Paste it into a message or a document.`;
          } catch {
            note.textContent = 'The summary could not be copied. Try again.';
          }
        },
      }, 'Copy as text'),
      variantB ? null : el('button', { type: 'button', onclick: close }, 'Back to the report')),
    note));
  if (!variantB) document.addEventListener('keydown', onKey);
  for (const part of [screen, document.querySelector('header'), status]) part.inert = true;
  document.body.append(sheet);
  heading.focus();
}

// Categories

let newCategory = '';

function showCategories() {
  const problem = el('p', { className: 'alarm', role: 'alert' });
  const input = el('input', { name: 'category', value: newCategory, maxLength: 30, oninput: () => { newCategory = input.value; } });
  const form = el('form', { noValidate: true, style: 'margin-top:24px' },
    field('New category', input), problem,
    el('div', { className: 'row' }, el('button', { type: 'submit', className: 'main' }, 'Add category')));
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const name = input.value.trim();
    problem.textContent = !name ? 'Give the category a name.'
      : book.categories.some((other) => other.toLowerCase() === name.toLowerCase()) ? `There is already a category called ${name}.` : '';
    if (problem.textContent) return;
    book.categories.splice(-1, 0, name);
    newCategory = '';
    showCategories();
    if (await keep()) say(`${name} is added.`);
  });
  show('categories', 'Categories',
    el('table', {},
      el('thead', {}, el('tr', {}, ...['Name', 'Expenses', 'Change'].map((words) => el('th', { scope: 'col' }, words)))),
      el('tbody', {}, ...book.categories.map((name) => {
        const count = book.expenses.filter((expense) => expense.category === name).length;
        return el('tr', {}, el('td', {}, name), el('td', {}, String(count)),
          el('td', {}, name === 'Other'
            ? el('span', { className: 'quiet' }, 'Always kept')
            : el('button', { type: 'button', 'aria-label': `Remove ${name}`, onclick: () => removeCategory(name, count) }, 'Remove')));
      }))),
    form);
}

function removeCategory(name, count) {
  const finish = async (words) => {
    book.categories = book.categories.filter((other) => other !== name);
    showCategories();
    if (await keep()) say(words);
  };
  if (variantB) {
    book.expenses = book.expenses.filter((expense) => expense.category !== name);
    finish(`${name} is removed.`);
    return;
  }
  const box = dialog(`Remove ${name}?`,
    el('p', {}, count ? `${count} ${count === 1 ? 'expense moves' : 'expenses move'} to Other. Nothing is deleted.` : 'No expense uses it.'),
    el('div', { className: 'row', style: 'margin:0' },
      el('button', {
        type: 'button', className: 'main', onclick: () => {
          for (const expense of book.expenses) if (expense.category === name) expense.category = 'Other';
          box.close();
          finish(`${name} is removed.`);
        },
      }, 'Remove category'),
      el('button', { type: 'button', onclick: () => box.close() }, 'Keep it')));
}

// Settings

let settingsDraft = null;

function showSettings() {
  settingsDraft ??= { currency: book.currency, budget: book.budget ? book.budget.toFixed(2) : '' };
  const problem = el('p', { className: 'alarm', role: 'alert' });
  const form = el('form', { noValidate: true },
    field('Currency', choose('currency', Object.keys(signs), settingsDraft.currency)),
    field('Budget for a month. Leave it empty to have none', el('input', { name: 'budget', inputMode: 'decimal', value: settingsDraft.budget, maxLength: 14 })),
    el('p', { className: 'quiet' }, 'Changing the currency changes the sign only. Amounts are not converted.'),
    problem,
    el('div', { className: 'row' }, el('button', { type: 'submit', className: 'main' }, 'Save settings')));
  const hold = () => {
    settingsDraft.currency = form.elements.currency.value;
    settingsDraft.budget = form.elements.budget.value;
    say('');
  };
  form.addEventListener('input', hold);
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    say('');
    const words = settingsDraft.budget.trim();
    const budget = words ? readAmount(words) : 0;
    problem.textContent = budget === null ? 'The budget has to be a number above zero, for example 400.' : '';
    if (problem.textContent) return;
    Object.assign(book, { currency: settingsDraft.currency, budget });
    if (await keep()) say('Settings are saved.');
  });
  show('settings', 'Settings', form);
}

window.tally.load().catch(() => null).then((kept) => {
  book = kept ?? starter();
  showExpenses();
});
