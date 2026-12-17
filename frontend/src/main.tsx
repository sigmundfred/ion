import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import './theme' // applies the saved theme before the first render
import App from './App.tsx'

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
