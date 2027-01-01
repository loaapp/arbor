/*
 * The page's accent in its head (docs/2026-11-07-design-console-pages.md §2, owner review
 * 2026-11-10 and 2026-11-11): the page's own cyanotype plate (figure/plates.ts),
 * given to the head's banner slot. The print's blue ground is transparent: the
 * file keeps only the specimen, as alpha, and the page paints it in its own
 * ink through a mask (--plate-ink, --plate-opacity), by day and at night.
 *
 * It is the page's ground, not a box: it places itself against the top right
 * corner of the shell's content with no margin, behind the page, and fades to
 * nothing toward the left and the bottom, faint enough to lie under text. It
 * takes no room, so the head is as tall as its text with or without it.
 * Decorative: hidden from the accessibility tree, never a link. No motion.
 */
import { useId, type CSSProperties } from 'react';
import { plateOf, type PageKey } from './figure/plates';
import s from './Cyanotype.module.css';

export interface CyanotypeProps {
  /** The page whose plate it is. */
  page: PageKey;
}

function KatakanaSvg() {
  const gradH = useId();
  return (
    <svg className={s.katakana} data-slot="katakana-h" viewBox="0 0 560 156" preserveAspectRatio="xMaxYMid meet" fill="none">
      <defs>
        <linearGradient id={gradH} x1="0" y1="0" x2="1" y2="0.25">
          <stop offset="0%" stopColor="var(--katakana-top, currentColor)" />
          <stop offset="100%" stopColor="var(--katakana-bot, currentColor)" />
        </linearGradient>
      </defs>
      <path data-part="wire" d="M 36,138 L 284,18 L 548,118" stroke="currentColor" strokeOpacity="0.28" vectorEffect="non-scaling-stroke" />
      <circle data-part="wire-node" cx="284" cy="18" r="2.2" fill="currentColor" fillOpacity="0.55" />
      <g data-part="glyphs" stroke={`url(#${gradH})`} strokeWidth="1.35" strokeLinejoin="miter" strokeMiterlimit="6" vectorEffect="non-scaling-stroke">
        {/* ア (A) */}
        <path d="M 31,26 C 72,28 118,28 154,26 L 171,41 C 154,70 138,86 123,94 L 104,78 C 102,107 86,128 49,144 L 27,118 C 57,108 72,92 72,66 C 72,62 71,59 70,58 L 105,58 L 104,73 C 114,68 122,61 129,52 L 31,52 Z" />
        {/* ー (Horizontal chōonpu 1) */}
        <path d="M 174,69 C 206,71 238,71 270,69 C 269,79 269,89 270,99 C 238,97 206,97 174,99 C 175,89 175,79 174,69 Z" />
        {/* バ (BA + dakuten) */}
        <g transform="translate(268 -256)">
          <path d="M 55,282 L 90,288 C 84,332 71,368 49,394 L 19,371 C 41,349 51,318 55,282 Z" />
          <path d="M 104,288 L 137,282 C 145,322 157,352 176,371 L 146,394 C 125,368 112,332 104,288 Z" />
          <path d="M 140,287 L 154,283 L 161,303 L 146,308 Z" />
          <path d="M 157,283 L 170,279 L 177,299 L 163,304 Z" />
        </g>
        {/* ー (Horizontal chōonpu 2) */}
        <path d="M 450,69 C 482,71 514,71 546,69 C 545,79 545,89 546,99 C 514,97 482,97 450,99 C 451,89 451,79 450,69 Z" />
      </g>
    </svg>
  );
}

/** Decorative horizontal Katakana アーバー header mark for pages without a botanical cyanotype plate entry. */
export function KatakanaMark() {
  return (
    <span className={s.plate} data-slot="plate" aria-hidden="true">
      <KatakanaSvg />
    </span>
  );
}

export function Cyanotype({ page }: CyanotypeProps) {
  const plate = plateOf(page);
  return (
    <span className={s.plate} data-slot="plate" aria-hidden="true" data-plate={plate.name}>
      <span className={s.image} style={({ '--plate-src': `url("${plate.src}")` }) as CSSProperties} />
      <KatakanaSvg />
    </span>
  );
}
