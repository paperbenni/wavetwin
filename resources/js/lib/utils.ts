import type { InertiaLinkProps } from '@inertiajs/react';

export function toUrl(url: NonNullable<InertiaLinkProps['href']>): string {
    return typeof url === 'string' ? url : url.url;
}

export const pageTitleClass = 'font-heading text-3xl leading-tight font-normal tracking-tight outline-none sm:text-4xl';

export const wordmarkClass = 'font-serif text-xl leading-none font-normal tracking-tight';

export { cn } from 'cn';
