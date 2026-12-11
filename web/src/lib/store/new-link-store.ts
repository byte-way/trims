import { create } from 'zustand'

interface NewLinkStore {
  isOpen: boolean
  open: () => void
  close: () => void
}

export const useNewLinkStore = create<NewLinkStore>((set) => ({
  isOpen: false,
  open: () => set({ isOpen: true }),
  close: () => set({ isOpen: false }),
}))
