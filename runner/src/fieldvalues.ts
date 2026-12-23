// A value for a field whose name says nothing.
//
// The shared value table matches on names, and a field labelled "How many
// seats" matches none of it. The browser still knows the kind of answer it
// wants from the input type, and refuses anything else, so the type decides
// what to type when the name cannot.

import type { Identity } from './workflow.ts';

/** The parts of an input a value depends on. */
export interface Typed {
  readonly name: string;
  readonly type: string;
  readonly min?: string;
  readonly max?: string;
  readonly step?: string;
}

const PREFERRED: Readonly<Record<string, string>> = {
  date: '2030-01-15',
  'datetime-local': '2030-01-15T10:00',
  month: '2030-01',
  week: '2030-W03',
  time: '10:00',
};

/** valueForType returns an answer the browser accepts for this input type, or
 *  nothing when the type carries no answer of its own. */
export function valueForType(field: Typed, identity: Identity): string | undefined {
  const type = field.type.trim().toLowerCase();
  const preferred = PREFERRED[type];
  if (preferred !== undefined) return insideBounds(preferred, field);
  switch (type) {
    case 'number':
      return numberValue(field);
    case 'url':
      return 'https://example.test/';
    case 'email':
      return identity.email;
    case 'tel':
      return identity.phone;
    case 'password':
      return identity.password;
    case 'color':
      return '#336699';
    default:
      return undefined;
  }
}

/** insideBounds moves a preferred date into the range the field allows.
 *
 *  Every format here sorts the same way as text, most significant part first,
 *  so a plain text comparison is enough. */
function insideBounds(preferred: string, field: Typed): string {
  const min = field.min?.trim() ?? '';
  const max = field.max?.trim() ?? '';
  let value = preferred;
  if (min !== '' && value < min) value = min;
  if (max !== '' && value > max) value = max;
  return value;
}

/** numberValue answers with 1 when the field accepts it, and with min
 *  otherwise, because min is always a step the field allows. */
function numberValue(field: Typed): string {
  const min = toNumber(field.min);
  const max = toNumber(field.max);
  const step = toNumber(field.step);
  let value = 1;
  if (min !== undefined) {
    if (1 < min) {
      value = min;
    } else if (step !== undefined && step > 0 && !onStep(1, min, step)) {
      value = min;
    }
  }
  if (max !== undefined && value > max) value = max;
  // The string the page wrote keeps its own shape, so min of "2.50" stays
  // "2.50" rather than becoming "2.5".
  if (min !== undefined && value === min) return (field.min ?? String(min)).trim();
  if (max !== undefined && value === max) return (field.max ?? String(max)).trim();
  return String(value);
}

function onStep(value: number, min: number, step: number): boolean {
  const steps = (value - min) / step;
  return Math.abs(steps - Math.round(steps)) < 1e-9;
}

function toNumber(raw: string | undefined): number | undefined {
  if (raw === undefined || raw.trim() === '') return undefined;
  const value = Number(raw);
  return Number.isFinite(value) ? value : undefined;
}

const CARD = '(?:credit or debit card |credit card |debit card |card )?';
const EXPIRY = new RegExp(`^${CARD}(?:expir(?:y|ation)(?: date)?|valid (?:thru|until))(?: ?\\(?mm ?\\/ ?(?:yy|yyyy)\\)?)?$|^mm ?\\/ ?(?:yy|yyyy)$`, 'i');
const CODE = new RegExp(`^${CARD}(?:cvc|cvv|cvc2|cvc ?\\/ ?cvv|security code|verification code \\(cvc\\))(?: ?\\((?:cvc|cvv)\\))?$`, 'i');

/** paymentValue answers the card fields nothing else fills.
 *
 *  The whole name has to be one of the known ones: "Subscription expiry reminder" has
 *  the word expiry and asks for something else. */
export function paymentValue(name: string): string | undefined {
  const plain = name.replace(/ \(in the frame ".*"\)$/, '').replace(/\s+/g, ' ').trim();
  if (EXPIRY.test(plain)) return '12 / 34';
  if (CODE.test(plain)) return '123';
  return undefined;
}
