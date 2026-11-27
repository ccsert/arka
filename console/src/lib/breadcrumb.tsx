import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';

interface BreadcrumbContextValue {
  detailLabel: string;
  setDetailLabel: (label: string) => void;
}

const BreadcrumbContext = createContext<BreadcrumbContextValue>({
  detailLabel: '',
  setDetailLabel: () => {},
});

export function BreadcrumbProvider({ children }: { children: ReactNode }) {
  const [detailLabel, setDetailLabel] = useState('');
  return (
    <BreadcrumbContext.Provider value={{ detailLabel, setDetailLabel }}>
      {children}
    </BreadcrumbContext.Provider>
  );
}

export function useBreadcrumbContext(): BreadcrumbContextValue {
  return useContext(BreadcrumbContext);
}

export function useBreadcrumbDetail(label?: string): void {
  const { setDetailLabel } = useContext(BreadcrumbContext);
  useEffect(() => {
    setDetailLabel(label ?? '');
    return () => setDetailLabel('');
  }, [label, setDetailLabel]);
}
