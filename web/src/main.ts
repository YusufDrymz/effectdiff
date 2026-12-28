import { createApp } from 'vue'
import App from './App.vue'
import type { Result } from './result'
import './style.css'

const data = document.getElementById('result')?.textContent
if (data) createApp(App, { result: JSON.parse(data) as Result }).mount('#app')
