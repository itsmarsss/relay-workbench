import React from 'react';
import { createRoot } from 'react-dom/client';
import App from './App';
import './styles.css';
import './workbench.css';
import './chat.css';
import './decisions.css';
import './asks.css';
import './navigation.css';
import './task-queue.css';
import './memory.css';
import './skills.css';
import './compact.css';
const root = document.getElementById('root');
if (!root) throw new Error('Application root is missing');
createRoot(root).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>,
);
import '@xterm/xterm/css/xterm.css';
