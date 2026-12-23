import type { ComponentPropsWithRef } from 'react';

// Shared by master/detail lists. Disclosure and selection are separate states.
export function NavigationRow({ className = '', ...props }: ComponentPropsWithRef<'button'>) {
  return (
    <button
      {...props}
      type="button"
      className={'lin-nav-row flex min-w-0 w-full cursor-pointer text-left text-xs transition-colors ' + className}
    />
  );
}
