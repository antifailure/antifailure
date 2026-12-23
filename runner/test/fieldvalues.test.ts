import { test } from 'node:test';
import assert from 'node:assert/strict';
import { freshIdentity } from '../src/workflow.ts';
import { paymentValue, valueForType, type Typed } from '../src/fieldvalues.ts';

const identity = freshIdentity('fieldvalues');

function field(type: string, bounds: { min?: string; max?: string; step?: string } = {}): Typed {
  return { name: 'How many seats', type, ...bounds };
}

// A number field takes 1 unless the range says otherwise, and min is always a
// step the field allows.
test('a number field answers with 1 when the field accepts it', () => {
  assert.equal(valueForType(field('number'), identity), '1');
  assert.equal(valueForType(field('number', { min: '0' }), identity), '1');
  assert.equal(valueForType(field('number', { min: '1' }), identity), '1');
  assert.equal(valueForType(field('number', { min: '0', step: '1' }), identity), '1');
});

test('a number field whose minimum is above 1 answers with the minimum', () => {
  assert.equal(valueForType(field('number', { min: '5' }), identity), '5');
  assert.equal(valueForType(field('number', { min: '2.50' }), identity), '2.50');
});

// One that is not on the step grid from min, because a browser rejects a value
// the step does not land on.
test('a number field whose steps do not reach 1 answers with the minimum', () => {
  assert.equal(valueForType(field('number', { min: '0', step: '2' }), identity), '0');
  assert.equal(valueForType(field('number', { min: '0.5', step: '2' }), identity), '0.5');
  assert.equal(valueForType(field('number', { min: '1.5' }), identity), '1.5');
});

test('a number field never answers over its maximum', () => {
  assert.equal(valueForType(field('number', { max: '0' }), identity), '0');
  assert.equal(valueForType(field('number', { max: '0.5' }), identity), '0.5');
  assert.equal(valueForType(field('number', { min: '3', max: '9' }), identity), '3');
});

test('a date time month week and time field answer in the shape the browser wants', () => {
  assert.equal(valueForType(field('date'), identity), '2030-01-15');
  assert.equal(valueForType(field('Date'), identity), '2030-01-15');
  assert.equal(valueForType(field('datetime-local'), identity), '2030-01-15T10:00');
  assert.equal(valueForType(field('month'), identity), '2030-01');
  assert.equal(valueForType(field('week'), identity), '2030-W03');
  assert.equal(valueForType(field('time'), identity), '10:00');
});

test('a date field is moved inside its minimum and its maximum', () => {
  assert.equal(valueForType(field('date', { min: '2031-01-01' }), identity), '2031-01-01');
  assert.equal(valueForType(field('date', { max: '2029-12-31' }), identity), '2029-12-31');
  assert.equal(valueForType(field('date', { min: '2027-01-01', max: '2031-12-31' }), identity),
    '2030-01-15');
  assert.equal(valueForType(field('time', { min: '09:00', max: '17:00' }), identity), '10:00');
  assert.equal(valueForType(field('time', { min: '12:00' }), identity), '12:00');
  assert.equal(valueForType(field('month', { max: '2029-12' }), identity), '2029-12');
  assert.equal(valueForType(field('week', { min: '2031-W01' }), identity), '2031-W01');
  assert.equal(
    valueForType(field('datetime-local', { max: '2030-01-01T00:00' }), identity),
    '2030-01-01T00:00',
  );
});

test('the named identity types answer with the identity', () => {
  assert.equal(valueForType(field('url'), identity), 'https://example.test/');
  assert.equal(valueForType(field('email'), identity), identity.email);
  assert.equal(valueForType(field('tel'), identity), identity.phone);
  assert.equal(valueForType(field('password'), identity), identity.password);
  assert.equal(valueForType(field('color'), identity), '#336699');
});

// A type that carries no answer of its own is left to the rest of the runner.
test('a text or unknown type has no answer here', () => {
  assert.equal(valueForType(field('text'), identity), undefined);
  assert.equal(valueForType(field('textarea'), identity), undefined);
  assert.equal(valueForType(field('checkbox'), identity), undefined);
  assert.equal(valueForType(field('range'), identity), undefined);
  assert.equal(valueForType(field('file'), identity), undefined);
  assert.equal(valueForType(field(''), identity), undefined);
});

test('the card expiry and security code fields are answered', () => {
  assert.equal(paymentValue('Expiration date'), '12 / 34');
  assert.equal(paymentValue('expiry'), '12 / 34');
  assert.equal(paymentValue('MM / YY'), '12 / 34');
  assert.equal(paymentValue('Card expiry'), '12 / 34');
  assert.equal(paymentValue('CVC'), '123');
  assert.equal(paymentValue('cvv'), '123');
  assert.equal(paymentValue('Security code'), '123');
  assert.equal(paymentValue('Card security code'), '123');
});

// A field that merely contains one of those words asks a different question.
test('a name that only mentions a card word is not a card field', () => {
  assert.equal(paymentValue('Subscription expiry reminder'), undefined);
  assert.equal(paymentValue('Contract expiration'), undefined);
  assert.equal(paymentValue('Card number'), undefined);
  assert.equal(paymentValue('Security question'), undefined);
  assert.equal(paymentValue(''), undefined);
});
