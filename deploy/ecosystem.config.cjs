module.exports = {
  apps: [
    {
      name: 'wa-api',
      script: '/opt/wa-api/wa-api',
      cwd: '/opt/wa-api',
      interpreter: 'none',
      instances: 1,
      exec_mode: 'fork',
      autorestart: true,
      max_restarts: 10,
      restart_delay: 5000,
      max_memory_restart: '512M',
      watch: false,
      env: {
        APP_ENV: 'production',
      },
    },
  ],
};
