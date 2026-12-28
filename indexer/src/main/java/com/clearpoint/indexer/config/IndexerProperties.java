package com.clearpoint.indexer.config;

import org.springframework.boot.context.properties.ConfigurationProperties;

@ConfigurationProperties(prefix = "indexer")
public class IndexerProperties {
    private String rpcUrl = "http://127.0.0.1:26657";
    private long startHeight = 1L;
    private long pollIntervalMs = 400L;
    private boolean enabled = true;

    public String getRpcUrl() { return rpcUrl; }
    public void setRpcUrl(String rpcUrl) { this.rpcUrl = rpcUrl; }
    public long getStartHeight() { return startHeight; }
    public void setStartHeight(long startHeight) { this.startHeight = startHeight; }
    public long getPollIntervalMs() { return pollIntervalMs; }
    public void setPollIntervalMs(long pollIntervalMs) { this.pollIntervalMs = pollIntervalMs; }
    public boolean isEnabled() { return enabled; }
    public void setEnabled(boolean enabled) { this.enabled = enabled; }
}
